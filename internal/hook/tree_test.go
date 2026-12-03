package hook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gitrun"
)

// TestATreeIsRemovedWhenItsFolderIsGoneWhateverGitAnswered: a throwaway tree
// whose git removal fails (as go-gitrun's 10 s deadline fails it under load)
// but whose folder the removal after it deletes is removed: the push keeps the
// task's answer, says what git answered in a note, and git's prune forgets the
// tree. A folder that is left after its removal, or whose removal fails, is
// still a refusal, whatever git answered. It swaps the removals, so it is not
// parallel.
func TestATreeIsRemovedWhenItsFolderIsGoneWhateverGitAnswered(t *testing.T) {
	timedOut := errors.New("git worktree remove: deadline (10s)")
	gitFails := func(context.Context, gitrun.Git, string, string) error { return timedOut }
	gitRemoves := removeWorktree
	folderLeft := func(*os.Root, string) error { return nil }
	folderFails := func(*os.Root, string) error { return errors.New("permission denied") }
	cases := []struct {
		name   string
		git    func(context.Context, gitrun.Git, string, string) error
		folder func(*os.Root, string) error
		code   int
		want   []string
		not    []string
	}{
		{"git fails, the folder is gone", gitFails, removeFolder, exitDone,
			[]string{"hatch hook pre-push: note: git worktree remove failed, but the throwaway tree's folder", "deadline (10s)"},
			[]string{"is not removed"}},
		{"git removes it, the folder is left", gitRemoves, folderLeft, exitRefused,
			[]string{"is not removed", "is left after its removal"},
			[]string{"note:"}},
		{"git fails, the folder is left", gitFails, folderLeft, exitRefused,
			[]string{"is not removed", "deadline (10s)", "is left after its removal"},
			[]string{"note:"}},
		{"git fails, the folder's removal fails", gitFails, folderFails, exitRefused,
			[]string{"is not removed", "deadline (10s)", "is left: permission denied"},
			[]string{"note:"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			swapRemovals(t, c.git, c.folder)
			tr := newTree(t, standinCfg{wd: true})
			code, out := tr.pushShas(t, []string{tr.first})
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("the push does not say %q:\n%s", w, out)
				}
			}
			for _, n := range c.not {
				if strings.Contains(out, n) {
					t.Errorf("the push says %q:\n%s", n, out)
				}
			}
			if c.code == exitDone {
				tr.gone(t)
			} else {
				leftover(t, tr)
			}
		})
	}
}

// swapRemovals makes the throwaway tree's removals git and folder until t
// ends.
func swapRemovals(t *testing.T, git func(context.Context, gitrun.Git, string, string) error, folder func(*os.Root, string) error) {
	t.Helper()
	wasGit, wasFolder := removeWorktree, removeFolder
	t.Cleanup(func() { removeWorktree, removeFolder = wasGit, wasFolder })
	removeWorktree, removeFolder = git, folder
}

// leftover removes the folder of the throwaway tree the stand-in last ran in
// when the test ends, and has git forget the tree.
func leftover(t *testing.T, tr tree) {
	t.Helper()
	b, err := os.ReadFile(tr.wdlog)
	if err != nil {
		t.Fatalf("the stand-in wrote no folder: %v", err)
	}
	dir := filepath.Dir(string(b))
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("the throwaway tree's folder %s is not left (%v)", dir, err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("the left folder %s is not removed: %v", dir, err)
		}
		gitT(t, tr.top, "worktree", "prune")
	})
}
