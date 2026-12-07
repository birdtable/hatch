package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/birdtable/go-files/appdirs"
	"github.com/birdtable/go-files/confine"
	"github.com/birdtable/go-files/trust"

	"github.com/birdtable/hatch/internal/gitrun"
)

// throwaway is a detached worktree of one pushed commit, made for one run of
// the task: tree, in a fresh folder name of the account's temp folder for
// hatch, base. tools is where --tools is linked in the tree, or "" while no
// link is made.
type throwaway struct {
	base  *os.Root
	name  string
	dir   string
	tree  string
	tools string
}

// away runs the task on sha in a throwaway tree: made, --tools linked in,
// --prepare run, then the task, with the full switch at full. The tree is
// removed after, pass or fail, and a tree that is left is a refusal, whatever
// the task answered. A tree whose git removal fails but whose folder is
// gone is removed: remove says so in a note, and the task's answer stands.
func (h *hook) away(ctx context.Context, sha, full, refs string) (code int) {
	short := h.short(ctx, sha)
	why := "is pushed and is not the clean HEAD"
	if h.c.isolated {
		why = "is pushed, and --isolated runs every push"
	}
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(h.stderr, "hatch hook pre-push: refused: "+format+"\n", a...)
		return exitRefused
	}
	t, err := h.newThrowaway(ctx, sha)
	if err != nil {
		return refuse("%s %s, and no throwaway tree could be made to run the task on it: %v", short, why, err)
	}
	defer func() {
		if err := t.remove(ctx, h.git, h.top, h.stderr); err != nil {
			fmt.Fprintf(h.stderr, "hatch hook pre-push: the throwaway tree of %s is not removed: %v\n", short, err)
			if code == exitDone {
				code = exitRefused
			}
		}
	}()
	if h.c.tools != "" {
		if err := t.linkTools(h.top, h.c.tools); err != nil {
			return refuse("%v", err)
		}
	}
	program := h.program
	if !h.c.builtin && strings.ContainsAny(h.c.task[0], `/\`) && !filepath.IsAbs(h.c.task[0]) {
		if program, err = find(t.tree, h.c.task[0], h.env); err != nil {
			return refuse("%s's tree: %v", short, err)
		}
	}
	env, err := h.goBuild(ctx, t.tree, h.env)
	if err != nil {
		return refuse("%v", err)
	}
	if h.c.fullWhen != "" {
		env = append(env, FullVar+"="+full)
	}
	if refs != "" {
		env = append(env, RefsVar+"="+refs)
	}
	fmt.Fprintf(h.stdout, "hatch hook pre-push: %s %s, so the task runs on it in a throwaway tree, %s\n", short, why, t.tree)
	if h.c.prepare != "" {
		args := append(slices.Clone(h.c.task[1:max(1, len(h.c.task)-1)]), h.c.prepare)
		fmt.Fprintf(h.stdout, "hatch hook pre-push: preparing it with %s\n", strings.Join(append([]string{h.c.task[0]}, args...), " "))
		if c := h.run(ctx, t.tree, program, args, env); c != exitDone {
			return refuse("--prepare %s failed in %s's tree (exit %d), so the task did not run on it", h.c.prepare, short, c)
		}
	}
	return h.runTask(ctx, t.tree, program, env)
}

// newThrowaway makes a fresh folder, 0700, by confine.MkdirFresh in
// appdirs.Temp's folder for hatch, kept apart from the clone's top, and
// sha's worktree in it, detached, by gitrun's AddWorktree: no hook of the
// clone's runs, post-checkout among them, as git's hooks folder is an empty one
// made beside the tree, and a clone whose own configuration defines a filter or
// includes a file is refused before the checkout. Its bound is the task's
// timeout, 15 minutes at most, as a large tree takes a while to check out.
func (h *hook) newThrowaway(ctx context.Context, sha string) (*throwaway, error) {
	tmp, err := appdirs.Temp("hatch", trust.Who{Apart: []string{h.top}})
	if err != nil {
		return nil, fmt.Errorf("no temp folder: %w", err)
	}
	base, err := os.OpenRoot(tmp)
	if err != nil {
		return nil, err
	}
	dir, name, err := confine.MkdirFresh(base, "pre-push-")
	if err != nil {
		return nil, errors.Join(fmt.Errorf("no fresh folder in %s: %w", tmp, err), base.Close())
	}
	if err := dir.Close(); err != nil {
		return nil, errors.Join(err, base.RemoveAll(name), base.Close())
	}
	t := &throwaway{base: base, name: name, dir: filepath.Join(tmp, name)}
	t.tree = filepath.Join(t.dir, "tree")
	err = base.Mkdir(filepath.Join(name, "hooks"), 0o700)
	if err == nil {
		err = h.git.AddWorktree(ctx, h.top, t.tree, sha, filepath.Join(t.dir, "hooks"), h.c.timeout)
	}
	if err != nil {
		return nil, errors.Join(err, t.remove(ctx, h.git, h.top, h.stderr))
	}
	return t, nil
}

// linkTools links the clone's --tools folder, rel from its top, at the same
// path in the tree, by confine.LinkFolder: a symbolic link, or on Windows a
// junction. The clone's folder is read through its links first, by
// confine.Resolve, which follows a junction too, so the link leads to a
// folder and not to another link. A folder the commit tracks at that path is
// a refusal, and nothing in the tree is replaced.
func (t *throwaway) linkTools(top, rel string) (err error) {
	src, err := confine.Resolve(filepath.Join(top, filepath.FromSlash(rel)))
	if err != nil {
		return fmt.Errorf("--tools %s: %w", rel, err)
	}
	if fi, err := os.Stat(src); err != nil {
		return fmt.Errorf("--tools %s is not in the clone: %w", rel, gitrun.Bare(err))
	} else if !fi.IsDir() {
		return fmt.Errorf("--tools %s is not a folder", rel)
	}
	r, err := os.OpenRoot(t.tree)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.Close()) }()
	at := filepath.FromSlash(rel)
	if parent := filepath.Dir(at); parent != "." {
		if err := r.MkdirAll(parent, 0o700); err != nil {
			return fmt.Errorf("--tools %s: its folder cannot be made in the throwaway tree: %w", rel, err)
		}
	}
	if err := confine.LinkFolder(r, src, at); err != nil {
		return fmt.Errorf("--tools %s is not linked into the throwaway tree %s: %w", rel, t.tree, err)
	}
	t.tools = filepath.Join(t.tree, at)
	return nil
}

// removeWorktree is git's removal of the worktree tree from the clone at top,
// held to go-gitrun's deadline, and removeFolder the removal of name inside
// base. Tests swap them for a removal that fails.
var (
	removeWorktree = func(ctx context.Context, git gitrun.Git, top, tree string) error {
		return git.R.RemoveWorktree(ctx, top, tree)
	}
	removeFolder = func(base *os.Root, name string) error { return base.RemoveAll(name) }
)

// remove takes the throwaway tree away: the link to --tools first, by itself,
// so nothing that removes the tree walks into the clone's tools; then the
// worktree, by git in the clone at top, which forgets it too; then the
// folder, inside base. A link that is left leaves the rest, and says so. A
// folder that is left after its removal is an error, whatever git answered.
// When git's removal fails (under load it can pass go-gitrun's 10 s deadline)
// and the folder is gone, the tree is removed: git's error is a note on notes,
// not an error, and git worktree prune forgets the tree. A prune that fails is
// a note too, as git prunes a worktree whose folder is gone by itself later.
func (t *throwaway) remove(ctx context.Context, git gitrun.Git, top string, notes io.Writer) error {
	if t.tools != "" {
		if err := os.Remove(t.tools); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.Join(fmt.Errorf("the link to --tools at %s is left, and so is the tree: %w", t.tools, err), t.base.Close())
		}
		t.tools = ""
	}
	var gitErr error
	if _, err := os.Lstat(t.tree); err == nil {
		gitErr = removeWorktree(ctx, git, top, t.tree)
	}
	if err := removeFolder(t.base, t.name); err != nil {
		return errors.Join(gitErr, fmt.Errorf("the folder %s is left: %w", t.dir, err), t.base.Close())
	}
	if _, err := t.base.Lstat(t.name); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(gitErr, fmt.Errorf("the folder %s is left after its removal", t.dir), t.base.Close())
	}
	if gitErr != nil {
		fmt.Fprintf(notes, "hatch hook pre-push: note: git worktree remove failed, but the throwaway tree's folder %s is removed: %v\n", t.dir, gitErr)
		if res, err := git.Run(ctx, top, "worktree", "prune"); err != nil || res.Code != 0 {
			if err == nil {
				err = fmt.Errorf("exit %d: %s", res.Code, strings.TrimSpace(string(res.Stderr)))
			}
			fmt.Fprintf(notes, "hatch hook pre-push: note: git worktree prune failed, so git prunes the tree's entry itself later: %v\n", err)
		}
	}
	return t.base.Close()
}
