// Package testgit runs the host's git for the setup of a test's repository,
// for tests only: no file but a _test.go file, or internal/gittest (itself
// imported by tests alone), imports it.
//
// Built on: the standard library, go-proc's proc.Run and go-gitrun's gitenv.
// Adds: Run and Out, which run git in a folder the test names under
// gitenv.Env over proc.Bare (no variable of the caller's and no configuration
// of the host's, so a test names its own identity with -c) and with
// gitenv.ReadArgs' pins, so no hook and no file system monitor of the
// repository runs, and replace refs are off.
// Configured by: the test, which names the folder and git's arguments.
package testgit

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
)

// timeout is how long one setup run of git may take.
const timeout = time.Minute

// Result is a git that ran: what it printed and how it exited.
type Result struct {
	Stdout, Stderr string
	Code           int
}

// Run runs git in dir with args and is its result, whatever its exit code. It
// fails t where git cannot be started, and skips it where PATH holds no git.
func Run(t testing.TB, dir string, args ...string) Result {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	res, err := proc.Run(context.Background(), proc.Cmd{
		Path:      path,
		Args:      gitenv.ReadArgs(dir, args...),
		Env:       gitenv.Env(proc.Bare(), "GIT_NO_REPLACE_OBJECTS=1"),
		Timeout:   timeout,
		MaxOutput: 1 << 24,
		Drain:     2 * time.Second,
	})
	if err != nil {
		t.Fatalf("git %s in a test repository: %v", verb(args), err)
	}
	return Result{Stdout: string(res.Stdout), Stderr: string(res.Stderr), Code: res.Code}
}

// Out is Run for a git that must exit 0, and is its stdout.
func Out(t testing.TB, dir string, args ...string) string {
	t.Helper()
	res := Run(t, dir, args...)
	if res.Code != 0 {
		t.Fatalf("git %s in a test repository exited %d: %s", verb(args), res.Code, res.Stderr)
	}
	return res.Stdout
}

// verb is git's command in args, past any -c setting before it.
func verb(args []string) string {
	for len(args) > 2 && args[0] == "-c" {
		args = args[2:]
	}
	if len(args) == 0 {
		return ""
	}
	return args[0]
}
