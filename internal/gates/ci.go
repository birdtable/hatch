package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The row that needs a file another account owns, which only root can plant. A test that skips fails the
// job, so the whole run leaves it out and, on Linux and macOS, it runs alone as root.
const (
	rootTest    = "TestAListAnotherAccountOwnsIsRefused"
	rootPackage = "github.com/birdtable/hatch/internal/names"
)

// parity are the tests that read the shared public-text folder, which test.yml's checks job runs with it.
var parity = []string{ //nolint:gochecknoglobals // a fixed list of test names
	"TestThePatternsAreTheSharedFilesAtThePinnedCommit",
	"TestTheGoScannerFindsWhatTheSharedCheckFinds",
}

// ciRun is one test job of birdtable/ci's go-lib.yml, which test.yml names as `task: ci`: go test over
// CI_PKGS with the race detector on Linux alone, shuffled and never from the cache, its events appended to
// CI_TEST_JSON for the job's count step, which is red on any failure and any skip. On Linux and macOS the
// root-only row then runs as root and must pass.
func ciRun(ctx context.Context, stdout, stderr io.Writer) int {
	events := os.Getenv("CI_TEST_JSON") //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
	if events == "" {
		say(stderr, "gates: ci: CI_TEST_JSON is not set: go-lib.yml sets it")
		return exitUsage
	}
	runner := os.Getenv("RUNNER_OS") //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
	if err := wholeHistory(ctx, stdout, stderr); err != nil {
		say(stderr, "gates: ci: %v", err)
		return exitRed
	}
	f, err := os.OpenFile(filepath.Clean(events), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // a file CI or this gate named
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
	timeout := os.Getenv("CI_TEST_TIMEOUT") //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
	if timeout == "" {
		timeout = "10m"
	}
	args, env := ciTestArgs(runner, timeout)
	pkgs := strings.Fields(os.Getenv("CI_PKGS")) //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	// The two parity tests read the shared public-text folder, so it is fetched when a package of this job is
	// internal/leak's, and they run there with the rest: every test runs in the one job whose packages hold it.
	if readsLeak(pkgs) {
		dir, code, err := sharedFolder(ctx, stdout, stderr)
		if err != nil || code != 0 {
			return finish(max(code, exitRed), err, stderr)
		}
		defer os.RemoveAll(dir) //nolint:errcheck // a temporary folder
		env = append(env, "HATCH_PUBLIC_TEXT_DIR="+filepath.Join(dir, "public-text"))
	}
	// The job's summary names the race input of go-lib.yml, which test.yml turns off: that input is go-lib's own race
	// jobs. This run has the race detector on Linux whatever it says, so the log says what ran.
	say(stdout, "gates: ci: go %s %s", strings.Join(args, " "), strings.Join(pkgs, " "))
	if slices.Contains(args, "-race") {
		say(stdout, "gates: ci: the race detector is on in this run (Linux), whatever the job's race input says")
	}
	code, err := start(ctx, "go", "", env, time.Hour, f, stderr, append(args, pkgs...)...)
	status = max(status, finish(code, err, stderr))

	// The row is in a file built for Unix, so it runs as root on Linux and macOS: no system leaves it out unrun.
	if runner != "Windows" {
		status = max(status, asRoot(ctx, events, runner == "Linux", f, stdout, stderr))
	}
	return status
}

// readsLeak says whether the packages a job tests hold internal/leak: named, or by a pattern that reaches it.
func readsLeak(pkgs []string) bool {
	for _, p := range pkgs {
		p = strings.TrimPrefix(filepath.ToSlash(p), "./")
		if p == "..." || p == "internal/..." || p == "internal/leak" || p == "github.com/birdtable/hatch/internal/leak" {
			return true
		}
	}
	return false
}

// ciTestArgs is the go test of one test job on the runner (RUNNER_OS) and its environment: shuffled, never from the
// cache, its events as JSON, only the root-only row left out (it runs as root), and the race detector on Linux alone.
func ciTestArgs(runner, timeout string) (args, env []string) {
	args = []string{"test", "-json", "-shuffle=on", "-count=1", "-timeout=" + timeout, "-skip=^" + rootTest + "$"}
	if runner == "Linux" {
		return append(args, "-race"), []string{"CGO_ENABLED=1"}
	}
	return args, nil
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
func asRoot(ctx context.Context, events string, race bool, f, stdout, stderr io.Writer) int {
	dir, err := os.MkdirTemp(os.Getenv("RUNNER_TEMP"), "names") //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
	if err != nil {
		say(stderr, "gates: ci: %v", err)
		return exitRed
	}
	bin := filepath.Join(dir, "names.test")
	build, env := []string{"test", "-c", "-o", bin, "./internal/names"}, []string(nil)
	if race {
		build, env = []string{"test", "-c", "-race", "-o", bin, "./internal/names"}, []string{"CGO_ENABLED=1"}
	}
	code, err := start(ctx, "go", "", env, 10*time.Minute, stdout, stderr, build...)
	if err != nil || code != 0 {
		return finish(max(code, exitRed), err, stderr)
	}
	code, err = start(ctx, "go", filepath.Join("internal", "names"), nil, 10*time.Minute, f, stderr,
		"tool", "test2json", "-p", rootPackage,
		"sudo", "-E", "env", "PATH="+os.Getenv("PATH"), bin, //nolint:forbidigo // the gate's own settings, which CI hands it in the environment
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

// say writes one line of the gate's own report. A write to the job's log or summary that fails has nowhere
// to be told.
func say(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, format+"\n", a...) //nolint:errcheck // as above
}
