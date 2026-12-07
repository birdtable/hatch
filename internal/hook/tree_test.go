package hook

import (
	"context"
	"errors"
	"io/fs"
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

// TestAFilterOnlyTheThrowawayTreeReadsIsRefused: an includeIf gitdir: that
// holds only for a linked work tree's git dir, so for no read made at the
// clone's top, brings a smudge filter to the throwaway tree's checkout alone.
// The push is refused before that checkout: the filter does not run, the task
// does not run and no tree is left. The same clone without the include pushes,
// its attribute naming a filter nothing defines.
//
// What it costs when this fails: a push runs a program of the configuration's.
func TestAFilterOnlyTheThrowawayTreeReadsIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		include bool
	}{{"with the include", true}, {"without it", false}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr := newTree(t, standinCfg{wd: true})
			side := t.TempDir()
			ran := filepath.Join(side, "ran")
			inc := filepath.Join(side, "included")
			gitT(t, tr.top, "config", "-f", inc, "filter.x.smudge", "echo ran >>'"+filepath.ToSlash(ran)+"' && cat")
			put(t, tr.top, ".git/info/attributes", "a.txt filter=x\n")
			if c.include {
				gitT(t, tr.top, "config", "includeIf.gitdir:**/worktrees/**.path", filepath.ToSlash(inc))
			}
			code, out := tr.pushShas(t, []string{tr.first})
			if _, err := os.Lstat(ran); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the smudge filter ran (%v):\n%s", err, out)
			}
			if !c.include {
				if code != exitDone {
					t.Errorf("exit %d, want %d:\n%s", code, exitDone, out)
				}
				tr.gone(t)
				return
			}
			if code != exitRefused || !strings.Contains(out, "includeif.gitdir:") {
				t.Errorf("exit %d, want %d and the include named:\n%s", code, exitRefused, out)
			}
			if got := tr.calls(t); got != nil {
				t.Errorf("the task ran: %q", got)
			}
			if strings.Contains(out, "is left") {
				t.Errorf("the throwaway tree's folder is left:\n%s", out)
			}
			tr.oneWorktree(t)
		})
	}
}
