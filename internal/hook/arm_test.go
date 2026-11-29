package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// armTree is a clone with both hooks committed as programs and no
// core.hooksPath: the top of its work tree.
func armTree(t *testing.T) string {
	t.Helper()
	top := t.TempDir()
	gitT(t, top, "init", "-q", "-b", "main")
	put(t, top, "hooks/pre-commit", "#!/bin/sh\n")
	put(t, top, "hooks/pre-push", "#!/bin/sh\n")
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/pre-commit", "hooks/pre-push")
	gitT(t, top, "commit", "-q", "-m", "hooks")
	return top
}

// hooksPathOf is core.hooksPath as the clone's own config holds it, each
// value on a line, or "" for none.
func hooksPathOf(t *testing.T, top string) string {
	t.Helper()
	p, err := os.ReadFile(filepath.Join(top, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	var vals []string
	for _, l := range strings.Split(string(p), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.EqualFold(strings.TrimSpace(k), "hookspath") {
			vals = append(vals, strings.TrimSpace(v))
		}
	}
	return strings.Join(vals, "\n")
}

// TestArmSetsTheHooksFolderAndArmedProvesIt: an unarmed clone is not armed,
// exit 1, with the fix; arm sets core.hooksPath to hooks in the clone's own
// config; armed then answers 0, and arm again changes nothing.
func TestArmSetsTheHooksFolderAndArmedProvesIt(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, "core.hooksPath is unset") || !strings.Contains(out, "run hatch hook arm") {
		t.Errorf("armed before arm: exit %d, want %d and the fix:\n%s", code, exitNotArmed, out)
	}
	for i := range 2 {
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone || !strings.Contains(out, "armed:") {
			t.Fatalf("arm, run %d: exit %d:\n%s", i+1, code, out)
		}
		if got := hooksPathOf(t, top); got != "hooks" {
			t.Errorf("arm, run %d: core.hooksPath is %q, want hooks", i+1, got)
		}
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
		t.Errorf("armed after arm: exit %d:\n%s", code, out)
	}
}

// TestArmFromALinkedWorktreeArmsTheClone: arm run at the top of a linked
// worktree writes the clone's own config, which every worktree shares.
func TestArmFromALinkedWorktreeArmsTheClone(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	wt := filepath.Join(t.TempDir(), "wt")
	gitT(t, top, "worktree", "add", "-q", "--detach", wt)
	if code, out := hookRun(t, wt, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm in a worktree: exit %d:\n%s", code, out)
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
		t.Errorf("armed in the clone after arm in its worktree: exit %d:\n%s", code, out)
	}
}

// TestArmNeverReplacesAnotherHooksPath: a core.hooksPath that holds another
// folder, or hooks beside another value, is a refusal that writes nothing,
// and armed answers not armed.
func TestArmNeverReplacesAnotherHooksPath(t *testing.T) {
	t.Parallel()
	for name, values := range map[string][]string{
		"another folder":           {".githooks"},
		"hooks and another folder": {"hooks", ".githooks"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			for _, v := range values {
				gitT(t, top, "config", "--add", "core.hooksPath", v)
			}
			before := hooksPathOf(t, top)
			if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, `core.hooksPath is already ".githooks"`) || !strings.Contains(out, "never replaces") {
				t.Errorf("arm: exit %d, want %d and the value named:\n%s", code, exitRefused, out)
			}
			if got := hooksPathOf(t, top); got != before {
				t.Errorf("a refused arm wrote core.hooksPath: %q, was %q", got, before)
			}
			if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, "not hooks") {
				t.Errorf("armed: exit %d, want %d:\n%s", code, exitNotArmed, out)
			}
		})
	}
}

// TestArmReadsTheWorktreesOwnConfig: with extensions.worktreeConfig on, a
// core.hooksPath in the worktree's own config, which git reads last, is
// another value too: arm refuses it and armed answers not armed.
func TestArmReadsTheWorktreesOwnConfig(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	gitT(t, top, "config", "extensions.worktreeConfig", "true")
	gitT(t, top, "config", "--worktree", "core.hooksPath", ".githooks")
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, `already ".githooks"`) {
		t.Errorf("arm: exit %d, want %d:\n%s", code, exitRefused, out)
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed {
		t.Errorf("armed: exit %d, want %d:\n%s", code, exitNotArmed, out)
	}
}

// TestArmAndArmedRefuseAVariableThatRedirectsGit: GIT_DIR, GIT_WORK_TREE,
// GIT_COMMON_DIR and any GIT_CONFIG name, in any case, are each a refusal of
// both, naming the variable, and arm writes nothing.
func TestArmAndArmedRefuseAVariableThatRedirectsGit(t *testing.T) {
	t.Parallel()
	for _, kv := range []string{"GIT_DIR=/elsewhere/.git", "GIT_WORK_TREE=/elsewhere", "GIT_COMMON_DIR=/elsewhere", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_PARAMETERS='core.hookspath'='x'", "Git_Config_Global=/elsewhere/config"} {
		name, _, _ := strings.Cut(kv, "=")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			for _, verb := range []string{"arm", "armed"} {
				code, out := hookRun(t, top, append(baseEnv(), kv), "", verb)
				if code != exitRefused || !strings.Contains(out, name+" is set") {
					t.Errorf("%s with %s: exit %d, want %d and the name:\n%s", verb, name, code, exitRefused, out)
				}
			}
			if got := hooksPathOf(t, top); got != "" {
				t.Errorf("a refused arm wrote core.hooksPath %q", got)
			}
		})
	}
}

// TestArmAndArmedRunFromTheTopAlone: below the top of the work tree, and
// outside any work tree, both refuse, and arm writes nothing.
func TestArmAndArmedRunFromTheTopAlone(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	sub := filepath.Join(top, "hooks")
	for _, verb := range []string{"arm", "armed"} {
		if code, out := hookRun(t, sub, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "not this folder") {
			t.Errorf("%s below the top: exit %d, want %d:\n%s", verb, code, exitRefused, out)
		}
		if code, out := hookRun(t, t.TempDir(), baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "no work tree here") {
			t.Errorf("%s outside a work tree: exit %d, want %d:\n%s", verb, code, exitRefused, out)
		}
	}
	if got := hooksPathOf(t, top); got != "" {
		t.Errorf("a refused arm wrote core.hooksPath %q", got)
	}
}

// TestArmAndArmedRefuseAHookThatIsNotARegularFile: a hook that is missing,
// a folder, or a link, and a hooks folder that is a link, are each a refusal
// of both, and arm writes nothing. A link is skipped where the system makes
// none.
func TestArmAndArmedRefuseAHookThatIsNotARegularFile(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		plant func(t *testing.T, top string)
		want  string
	}{
		"a missing hook": {func(t *testing.T, top string) { must(t, os.Remove(filepath.Join(top, "hooks", "pre-push"))) },
			"hooks/pre-push is not a file of this work tree"},
		"a hook that is a folder": {func(t *testing.T, top string) {
			must(t, os.Remove(filepath.Join(top, "hooks", "pre-push")))
			must(t, os.Mkdir(filepath.Join(top, "hooks", "pre-push"), 0o700))
		}, "hooks/pre-push is a link or not a regular file"},
		"a hook that is a link": {func(t *testing.T, top string) {
			put(t, top, "elsewhere/pre-push", "#!/bin/sh\n")
			must(t, os.Remove(filepath.Join(top, "hooks", "pre-push")))
			link(t, filepath.Join(top, "elsewhere", "pre-push"), filepath.Join(top, "hooks", "pre-push"))
		}, "hooks/pre-push is a link or not a regular file"},
		"a hooks folder that is a link": {func(t *testing.T, top string) {
			must(t, os.Rename(filepath.Join(top, "hooks"), filepath.Join(top, "elsewhere")))
			link(t, filepath.Join(top, "elsewhere"), filepath.Join(top, "hooks"))
		}, "hooks is a link or not a folder"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			c.plant(t, top)
			for _, verb := range []string{"arm", "armed"} {
				if code, out := hookRun(t, top, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, c.want) {
					t.Errorf("%s: exit %d, want %d and %q:\n%s", verb, code, exitRefused, c.want, out)
				}
			}
			if got := hooksPathOf(t, top); got != "" {
				t.Errorf("a refused arm wrote core.hooksPath %q", got)
			}
		})
	}
}

// TestArmedProvesEachHookIsCommittedAsAProgram: a hook committed with mode
// 100644, and one that is not committed, are each not armed, exit 1, naming
// the hook, though core.hooksPath is hooks.
func TestArmedProvesEachHookIsCommittedAsAProgram(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		plant func(t *testing.T, top string)
		want  string
	}{
		"mode 100644": {func(t *testing.T, top string) {
			gitT(t, top, "update-index", "--chmod=-x", "hooks/pre-commit")
			gitT(t, top, "commit", "-q", "-m", "not a program")
		}, "hooks/pre-commit is committed with mode 100644, not 100755"},
		"not committed": {func(t *testing.T, top string) {
			gitT(t, top, "rm", "-q", "--cached", "hooks/pre-push")
			gitT(t, top, "commit", "-q", "-m", "untracked")
		}, "hooks/pre-push is not committed"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			gitT(t, top, "config", "core.hooksPath", "hooks")
			c.plant(t, top)
			if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, c.want) {
				t.Errorf("exit %d, want %d and %q:\n%s", code, exitNotArmed, c.want, out)
			}
		})
	}
}

// TestArmTakesAnotherHooksFolder: --hooks names the folder, set and proved
// as given; a folder outside the tree's rule is the usage, as is an argument.
func TestArmTakesAnotherHooksFolder(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	must(t, os.MkdirAll(filepath.Join(top, "tools"), 0o700))
	gitT(t, top, "mv", "hooks", "tools/githooks")
	gitT(t, top, "commit", "-q", "-m", "moved")
	if code, out := hookRun(t, top, baseEnv(), "", "arm", "--hooks", "tools/githooks"); code != exitDone {
		t.Fatalf("arm --hooks tools/githooks: exit %d:\n%s", code, out)
	}
	if got := hooksPathOf(t, top); got != "tools/githooks" {
		t.Errorf("core.hooksPath is %q, want tools/githooks", got)
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed", "--hooks", "tools/githooks"); code != exitDone {
		t.Errorf("armed --hooks tools/githooks: exit %d:\n%s", code, out)
	}
	for _, args := range [][]string{{"arm", "x"}, {"arm", "--hooks", "../x"}, {"arm", "--hooks", "/x"}, {"armed", "--hooks", "."}, {"armed", "--hooks", "a//b"}, {"arm", "--nope"}} {
		if code, out := hookRun(t, top, baseEnv(), "", args...); code != exitUsage || !strings.Contains(out, "usage:") {
			t.Errorf("%q: exit %d, want %d and the usage:\n%s", args, code, exitUsage, out)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// link makes a symbolic link at at to target, or skips t where the system
// makes none for this account.
func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no symbolic link here: %v", err)
	}
}
