// Package testgit runs the host's git for the setup of a test's repository,
// for tests only: no file but a _test.go file, or internal/gittest (itself
// imported by tests alone), imports it.
//
// Built on: the standard library and go-gitrun's gitenv and gitenv/gittest.
// Adds: Run and Out, which run git in a folder the test names under the
// environment gittest.Git makes (no configuration of the host's, an identity
// of the test's own) and with gitenv.ReadArgs' pins, so no hook and no file
// system monitor of the repository runs, and replace refs are off.
// Configured by: the test, which names the folder and git's arguments.
package testgit

import (
	"bytes"
	"context"
	"os/exec" //nolint:depguard // test setup only: a test's git runs under t, and hatch's own runner is go-gitrun
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-gitrun/gitenv/gittest"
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
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, gittest.GitPath(t), gitenv.ReadArgs(dir, args...)...) //nolint:gosec // the host's git, run on a test's own arguments
	cmd.Env = append(gittest.Git(t.TempDir()), "GIT_NO_REPLACE_OBJECTS=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res := Result{}
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("git %s in a test repository: %v", verb(args), err)
		}
		res.Code = ee.ExitCode()
	}
	res.Stdout, res.Stderr = stdout.String(), stderr.String()
	return res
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
