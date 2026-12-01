// Package gittest makes the git repositories hatch's tests work in.
//
// Built on: the standard library and internal/gitrun.
// Adds: each repository's own config turns automatic maintenance and gc off,
// so no commit, merge or push in a test starts a detached git that can still
// hold the run's output, which go-proc reports as a failed run. The setting is
// in the repository, so it holds for every git run there, whoever starts it.
// Configured by: the test, which names the folder and git init's flags.
package gittest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
)

// Init makes a repository at dir, which it creates if need be, with git init
// and flags, and quiets it. It skips
// the test where PATH holds no git, and fails it where git fails.
func Init(t testing.TB, dir string, flags ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	run(t, dir, append([]string{"init", "-q"}, flags...)...)
	Quiet(t, dir)
}

// Quiet turns automatic maintenance and gc off in the config of the repository
// at dir. A test that clones calls it on the clone, which takes no config from
// what it was cloned from.
func Quiet(t testing.TB, dir string) {
	t.Helper()
	run(t, dir, "config", "maintenance.auto", "false")
	run(t, dir, "config", "gc.auto", "0")
}

func run(t testing.TB, dir string, args ...string) {
	t.Helper()
	p, err := gitrun.Find()
	if err != nil {
		t.Skip("git is not on PATH")
	}
	g := gitrun.Git{Path: p, Timeout: time.Minute, MaxOutput: 1 << 20}
	if _, err := g.Out(context.Background(), dir, args...); err != nil {
		t.Fatalf("git %s in a test repository: %v", args[0], err)
	}
}
