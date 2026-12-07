package gitrun_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/testgit"
)

// AddWorktree fetches nothing: in a partial clone that lacks a file of the
// commit it is an error, and the file stays unfetched. The same add in a full
// clone makes the tree.
//
// What it costs when this fails: a push reaches out to a remote, or runs the
// task on a tree that is not the commit's.
func TestAddWorktreeFetchesNothingInAPartialClone(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	src := filepath.Join(top, "src")
	gittest.Init(t, src, "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testgit.Out(t, src, "add", "a.txt")
	testgit.Out(t, src, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "one")
	testgit.Out(t, src, "config", "uploadpack.allowFilter", "true")
	sha := strings.TrimSpace(testgit.Out(t, src, "rev-parse", "HEAD"))
	g, err := gitrun.Open(10*time.Second, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string, flags ...string) (string, error) {
		clone := filepath.Join(top, name)
		args := append([]string{"-c", "protocol.file.allow=always", "clone", "-q", "--no-local", "--no-checkout"}, flags...)
		testgit.Out(t, top, append(args, src, clone)...)
		gittest.Quiet(t, clone)
		return clone, g.AddWorktree(context.Background(), clone, filepath.Join(top, name+"-tree"), sha, t.TempDir(), time.Minute)
	}
	if _, err := add("full"); err != nil {
		t.Fatalf("a full clone, the control: %v", err)
	}
	partial, err := add("partial", "--filter=blob:none")
	if err == nil {
		t.Error("a partial clone that lacks a.txt made a tree, want an error")
	}
	if missing := testgit.Out(t, partial, "rev-list", "--objects", "--missing=print", sha); !strings.Contains(missing, "?") {
		t.Errorf("the partial clone lacks no object after the add, so it was fetched:\n%s", missing)
	}
}
