package shim

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
)

// The shim refuses a pin or a sum that differs from origin/main's, so a branch never picks its own check: a pin
// older than main's, a pin newer than main's and a changed sum are refused before go runs, the same files as main's
// are not, a push with no origin/main, or a main that holds no pin, is too, and HATCH_ALLOW_HOOKS=1, the operator's grant, passes a
// difference.
//
// What it costs when this fails: a branch pins an older hatch that lacks a check, and the push is judged by it.
func TestTheShimRefusesAPinOrSumThatDiffersFromOriginMains(t *testing.T) {
	t.Parallel()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("sh is not on PATH: %v", err)
	}
	const (
		newer = "module x\n\ngo 1.24\n\ntool github.com/birdtable/hatch/cmd/hatch\n\nrequire github.com/birdtable/hatch v0.19.4\n"
		older = "module x\n\ngo 1.24\n\ntool github.com/birdtable/hatch/cmd/hatch\n\nrequire github.com/birdtable/hatch v0.18.0\n"
	)
	run := func(dir, name string, extra []string, args ...string) (int, string) {
		t.Helper()
		env := gitenv.Repo(os.Environ(), append([]string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid",
			"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local"}, extra...)...)
		res, err := proc.Run(t.Context(), proc.Cmd{Path: name, Args: args, Dir: dir, Env: env, Timeout: 5 * time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
		if err != nil {
			t.Fatalf("%s %v did not run: %v", name, args, err)
		}
		return res.Code, string(res.Stdout) + string(res.Stderr)
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// setup is a clone whose origin/main holds the pin and the sum, and whose work tree holds the given ones.
	setup := func(mainPin, mainSum, pin, sum string, withMain bool) string {
		t.Helper()
		dir := t.TempDir()
		gittest.Init(t, dir, "-b", "main")
		if err := os.MkdirAll(filepath.Join(dir, "tools"), 0o755); err != nil {
			t.Fatal(err)
		}
		if mainPin != "" {
			write(dir, PinPath, mainPin)
			write(dir, SumPath, mainSum)
		}
		if code, out := run(dir, gitPath, nil, "add", "-A"); code != 0 {
			t.Fatalf("git add: %s", out)
		}
		if code, out := run(dir, gitPath, nil, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "main"); code != 0 {
			t.Fatalf("git commit: %s", out)
		}
		if withMain {
			if code, out := run(dir, gitPath, nil, "update-ref", "refs/remotes/origin/main", "HEAD"); code != 0 {
				t.Fatalf("git update-ref: %s", out)
			}
		}
		write(dir, PinPath, pin)
		write(dir, SumPath, sum)
		write(dir, "pre-push", Text)
		return dir
	}
	shim := func(dir string, extra ...string) (int, string) {
		return run(dir, shPath, extra, "pre-push", "origin", "https://example.invalid/r.git")
	}
	const refusal = "pre-push: refused: tools/hatch."

	for name, c := range map[string]struct {
		mainPin, mainSum, pin, sum string
		withMain                   bool
	}{
		"a pin older than main's":           {newer, "a\n", older, "a\n", true},
		"a pin newer than main's":           {older, "a\n", newer, "a\n", true},
		"a sum changed from main's":         {newer, "a\n", newer, "b\n", true},
		"a first push, with no origin/main": {newer, "a\n", newer, "a\n", false},
		"a main that holds no pin":          {"", "", newer, "a\n", true},
	} {
		code, out := shim(setup(c.mainPin, c.mainSum, c.pin, c.sum, c.withMain))
		if code != 2 || !strings.Contains(out, refusal) || !strings.Contains(out, "origin/main") {
			t.Errorf("%s: the shim did not refuse before go ran (exit %d):\n%s", name, code, out)
		}
		code, out = shim(setup(c.mainPin, c.mainSum, c.pin, c.sum, c.withMain), "HATCH_ALLOW_HOOKS=1")
		if strings.Contains(out, refusal) {
			t.Errorf("%s: HATCH_ALLOW_HOOKS=1 did not pass the difference (exit %d):\n%s", name, code, out)
		}
	}
	for name, dir := range map[string]string{
		"the pin and sum main holds":          setup(newer, "a\n", newer, "a\n", true),
		"a CRLF checkout of main's LF files":  setup(newer, "a\n", strings.ReplaceAll(newer, "\n", "\r\n"), "a\r\n", true),
		"an LF checkout of main's CRLF files": setup(strings.ReplaceAll(newer, "\n", "\r\n"), "a\r\n", newer, "a\n", true),
	} {
		if code, out := shim(dir); strings.Contains(out, refusal) {
			t.Errorf("%s: the shim refused (exit %d):\n%s", name, code, out)
		}
	}
}
