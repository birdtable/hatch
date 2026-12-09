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
var timed = []string{ //nolint:gochecknoglobals // a fixed list of test names
	"TestTheExemptStepTimeOnSixteenMiB",
	"TestTheExemptStepTimeOnOneBlobOf6Dot5MB",
	"TestTheExemptStepTimeOnEighteenBlobsOf6Dot5MB",
}

// parity are the tests that read the shared public-text folder, which test.yml's checks job runs with it.
var parity = []string{ //nolint:gochecknoglobals // a fixed list of test names
	"TestThePatternsAreTheSharedFilesAtThePinnedCommit",
	"TestTheGoScannerFindsWhatTheSharedCheckFinds",
}

// ciRun is one test job of birdtable/ci's go-lib.yml, which test.yml names as `task: ci`: go test over
// CI_PKGS with the race detector on Linux alone, shuffled and never from the cache, its events appended to
// CI_TEST_JSON for the job's count step, which is red on any failure and any skip. On Linux the root-only
// row then runs as root and must pass. The exempt step's times are printed last and gate nothing.
func ciRun(ctx context.Context, stdout, stderr io.Writer) int {
	events := setting("CI_TEST_JSON")
	if events == "" {
		say(stderr, "gates: ci: CI_TEST_JSON is not set: go-lib.yml sets it")
		return exitUsage
	}
	runner := setting("RUNNER_OS")
	if err := wholeHistory(ctx, stdout, stderr); err != nil {
		say(stderr, "gates: ci: %v", err)
		return exitRed
	}
	f, err := appendTo(events)
	if err != nil {
		say(stderr, "gates: ci: %v", err)
		return exitRed
	}
	defer f.Close() //nolint:errcheck // every write was a whole line, already made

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

	args, env := testArgs(runner, setting("CI_TEST_TIMEOUT"), strings.Fields(setting("CI_PKGS")))
	code, err := start(ctx, "go", "", env, time.Hour, f, stderr, args...)
	status = max(status, finish(code, err, stderr))

	if runner == "Linux" {
		status = max(status, asRoot(ctx, events, f, stdout, stderr))
	}
	exemptTimes(ctx, stdout, stderr)
	return status
}

// testArgs are one test job's go test arguments and environment: the race detector on Linux alone, and
// the rows that have a step of their own or in test.yml left out.
func testArgs(runner, timeout string, pkgs []string) ([]string, []string) {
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
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	return append(args, pkgs...), env
}

// setting reads one of the settings CI hands the gate in its environment.
func setting(name string) string {
	return os.Getenv(name) //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
}

// appendTo opens a file CI or this gate named, to add whole lines to it.
func appendTo(path string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // a file CI or this gate named
	if err != nil {
		return nil, fmt.Errorf("to append: %w", err)
	}
	return f, nil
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
	say(stderr, "::error::-skip names %s, which %s does not have", name, pkg)
	return false
}

// asRoot runs the root-only row under sudo, from a test binary built first, appends its events, and is red
// unless that row has a pass event of its own.
func asRoot(ctx context.Context, events string, f, stdout, stderr io.Writer) int {
	dir, err := os.MkdirTemp(setting("RUNNER_TEMP"), "names")
	if err != nil {
		say(stderr, "gates: ci: %v", err)
		return exitRed
	}
	bin := filepath.Join(dir, "names.test")
	code, err := start(ctx, "go", "", []string{"CGO_ENABLED=1"}, 10*time.Minute, stdout, stderr, "test", "-c", "-race", "-o", bin, "./internal/names")
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	code, err = start(ctx, "go", filepath.Join("internal", "names"), nil, 10*time.Minute, f, stderr,
		"tool", "test2json", "-p", rootPackage,
		"sudo", "-E", "env", "PATH="+setting("PATH"), bin,
		"-test.v=test2json", "-test.count=1", "-test.run=^"+rootTest+"$")
	status := finish(code, err, stderr)
	passed, err := passes(events, rootTest)
	if err != nil {
		say(stderr, "gates: ci: %v", err)
		return exitRed
	}
	say(stdout, "root row: %d pass", passed)
	if passed != 1 {
		say(stderr, "::error::%s has no pass event", rootTest)
		return exitRed
	}
	return status
}

// passes counts the pass events of the test called name in the go test -json file at path.
func passes(path, name string) (int, error) {
	f, err := os.Open(filepath.Clean(path)) //nolint:gosec // a file CI or this gate named
	if err != nil {
		return 0, fmt.Errorf("the test events: %w", err)
	}
	defer f.Close() //nolint:errcheck // read only
	n := 0
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<24)
	for lines.Scan() {
		var e struct{ Action, Test string }
		if json.Unmarshal(lines.Bytes(), &e) == nil && e.Test == name && e.Action == "pass" {
			n++
		}
	}
	if err := lines.Err(); err != nil {
		return 0, fmt.Errorf("the test events: %w", err)
	}
	return n, nil
}

// exemptTimes prints the exempt step's time figures, for the pull request to state, and copies them to the
// job summary. A failure of it is not the job's.
func exemptTimes(ctx context.Context, stdout, stderr io.Writer) {
	var out strings.Builder
	code, err := start(ctx, "go", "", nil, 15*time.Minute, io.MultiWriter(stdout, &out), stderr,
		"test", "-count=1", "-v", "-run", "^TestTheExemptStepTimeOn", "./internal/leak")
	if err != nil || code != 0 {
		say(stderr, "gates: ci: the exempt step's times did not run clean: exit %d: %v (gates nothing)", code, err)
	}
	summary := setting("GITHUB_STEP_SUMMARY")
	if summary == "" {
		return
	}
	f, err := appendTo(summary)
	if err != nil {
		say(stderr, "gates: ci: %v", err)
		return
	}
	defer f.Close() //nolint:errcheck // every write was a whole line, already made
	for line := range strings.Lines(out.String()) {
		if strings.Contains(line, "hatch exempt timing") {
			say(f, "%s", strings.TrimSuffix(line, "\n"))
		}
	}
}

// say writes one line of the gate's own report. A write to the job's log or summary that fails has nowhere
// to be told.
func say(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, format+"\n", a...) //nolint:errcheck // as above
}
