package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The row that needs a file another account owns, which only root can plant. A test that skips fails the
// job, so the whole run leaves it out and, on Linux, it runs alone as root.
const (
	rootTest    = "TestAListAnotherAccountOwnsIsRefused"
	rootPackage = "github.com/birdtable/hatch/internal/names"
)

// timed are the exempt step's time figures: run without -race, as a time under it says nothing of the
// hook's, and gating nothing.
var timed = []string{
	"TestTheExemptStepTimeOnSixteenMiB",
	"TestTheExemptStepTimeOnOneBlobOf6Dot5MB",
	"TestTheExemptStepTimeOnEighteenBlobsOf6Dot5MB",
}

// parity are the tests that read the shared public-text folder, which test.yml's checks job runs with it.
var parity = []string{
	"TestThePatternsAreTheSharedFilesAtThePinnedCommit",
	"TestTheGoScannerFindsWhatTheSharedCheckFinds",
}

// ciRun is one test job of birdtable/ci's go-lib.yml, which test.yml names as `task: ci`: go test over
// CI_PKGS with the race detector on Linux alone, shuffled and never from the cache, its events appended to
// CI_TEST_JSON for the job's count step, which is red on any failure and any skip. On Linux the root-only
// row then runs as root and must pass. The exempt step's times are printed last and gate nothing.
func ciRun(ctx context.Context, stdout, stderr io.Writer) int {
	events := os.Getenv("CI_TEST_JSON")
	if events == "" {
		fmt.Fprintln(stderr, "gates: ci: CI_TEST_JSON is not set: go-lib.yml sets it")
		return exitUsage
	}
	runner := os.Getenv("RUNNER_OS")
	if err := wholeHistory(ctx, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "gates: ci: %v\n", err)
		return exitRed
	}
	f, err := os.OpenFile(filepath.Clean(events), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "gates: ci: %v\n", err)
		return exitRed
	}
	defer func() { _ = f.Close() }()

	status := exitOK
	// Each name left out with -skip must be a real test, so a rename cannot drop one unseen. The root
	// row is in a file built for Unix only, so Windows has no such test to find.
	if runner != "Windows" && !named(ctx, "./internal/names", rootTest, stderr) {
		status = exitRed
	}
	for _, name := range timed {
		if !named(ctx, "./internal/leak", name, stderr) {
			status = exitRed
		}
	}

	timeout := os.Getenv("CI_TEST_TIMEOUT")
	if timeout == "" {
		timeout = "10m"
	}
	skip := append(append([]string{rootTest}, timed...), parity...)
	args := []string{"test", "-json", "-shuffle=on", "-count=1", "-timeout=" + timeout,
		"-skip=^(" + strings.Join(skip, "|") + ")$"}
	var env []string
	if runner == "Linux" {
		args = append(args, "-race")
		env = []string{"CGO_ENABLED=1"}
	}
	pkgs := strings.Fields(os.Getenv("CI_PKGS"))
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	code, err := start(ctx, "go", "", env, time.Hour, f, stderr, append(args, pkgs...)...)
	status = max(status, finish(code, err, stderr))

	if runner == "Linux" {
		status = max(status, asRoot(ctx, events, f, stdout, stderr))
	}
	exemptTimes(ctx, stdout, stderr)
	return status
}

// wholeHistory fetches the history and tags a shallow checkout leaves out, which tests read. go-lib.yml's
// test jobs check out one commit.
func wholeHistory(ctx context.Context, stdout, stderr io.Writer) error {
	var out strings.Builder
	code, err := start(ctx, "git", "", nil, time.Minute, &out, stderr, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return fmt.Errorf("git rev-parse: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("git rev-parse: exit %d", code)
	}
	if strings.TrimSpace(out.String()) != "true" {
		return nil
	}
	code, err = start(ctx, "git", "", nil, 5*time.Minute, stdout, stderr, "fetch", "--quiet", "--unshallow", "--tags", "origin")
	if err != nil {
		return fmt.Errorf("git fetch --unshallow: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("git fetch --unshallow: exit %d", code)
	}
	return nil
}

// named says whether pkg has a test called name.
func named(ctx context.Context, pkg, name string, stderr io.Writer) bool {
	var out strings.Builder
	code, err := start(ctx, "go", "", nil, 10*time.Minute, &out, stderr, "test", "-list", "^"+name+"$", pkg)
	if err == nil && code == 0 {
		for line := range strings.Lines(out.String()) {
			if strings.TrimSpace(line) == name {
				return true
			}
		}
	}
	fmt.Fprintf(stderr, "::error::-skip names %s, which %s does not have\n", name, pkg)
	return false
}

// asRoot runs the root-only row under sudo, from a test binary built first, appends its events, and is red
// unless that row has a pass event of its own.
func asRoot(ctx context.Context, events string, f, stdout, stderr io.Writer) int {
	dir, err := os.MkdirTemp(os.Getenv("RUNNER_TEMP"), "names")
	if err != nil {
		fmt.Fprintf(stderr, "gates: ci: %v\n", err)
		return exitRed
	}
	bin := filepath.Join(dir, "names.test")
	code, err := start(ctx, "go", "", []string{"CGO_ENABLED=1"}, 10*time.Minute, stdout, stderr, "test", "-c", "-race", "-o", bin, "./internal/names")
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	code, err = start(ctx, "go", filepath.Join("internal", "names"), nil, 10*time.Minute, f, stderr,
		"tool", "test2json", "-p", rootPackage,
		"sudo", "-E", "env", "PATH="+os.Getenv("PATH"), bin,
		"-test.v=test2json", "-test.count=1", "-test.run=^"+rootTest+"$")
	status := finish(code, err, stderr)
	passed, err := passes(events, rootTest)
	if err != nil {
		fmt.Fprintf(stderr, "gates: ci: %v\n", err)
		return exitRed
	}
	fmt.Fprintf(stdout, "root row: %d pass\n", passed)
	if passed != 1 {
		fmt.Fprintf(stderr, "::error::%s has no pass event\n", rootTest)
		return exitRed
	}
	return status
}

// passes counts the pass events of the test called name in the go test -json file at path.
func passes(path, name string) (int, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	n := 0
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<24)
	for lines.Scan() {
		var e struct{ Action, Test string }
		if json.Unmarshal(lines.Bytes(), &e) == nil && e.Test == name && e.Action == "pass" {
			n++
		}
	}
	return n, lines.Err()
}

// exemptTimes prints the exempt step's time figures, for the pull request to state, and copies them to the
// job summary. A failure of it is not the job's.
func exemptTimes(ctx context.Context, stdout, stderr io.Writer) {
	var out strings.Builder
	code, err := start(ctx, "go", "", nil, 15*time.Minute, io.MultiWriter(stdout, &out), stderr,
		"test", "-count=1", "-v", "-run", "^TestTheExemptStepTimeOn", "./internal/leak")
	if err != nil || code != 0 {
		fmt.Fprintf(stderr, "gates: ci: the exempt step's times did not run clean: exit %d: %v (gates nothing)\n", code, err)
	}
	summary := os.Getenv("GITHUB_STEP_SUMMARY")
	if summary == "" {
		return
	}
	f, err := os.OpenFile(filepath.Clean(summary), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "gates: ci: %v\n", err)
		return
	}
	defer func() { _ = f.Close() }()
	for line := range strings.Lines(out.String()) {
		if strings.Contains(line, "hatch exempt timing") {
			_, _ = io.WriteString(f, line)
		}
	}
}
