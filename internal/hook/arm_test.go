package hook

import (
	"errors"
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

const (
	mainPreCommit = "#!/bin/sh\nexit 0\n"
	mainPrePush   = "#!/bin/sh\nexit 0\n# main's\n"
)

// armTree is a clone with both hooks committed as programs, origin/main at
// its commit, and no core.hooksPath: the top of its work tree.
func armTree(t *testing.T) string {
	t.Helper()
	top := t.TempDir()
	gittest.Init(t, top, "-b", "main")
	putHook(t, top, "pre-commit", mainPreCommit)
	putHook(t, top, "pre-push", mainPrePush)
	putProgram(t, top, "main's")
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/pre-commit", "hooks/pre-push")
	gitT(t, top, "commit", "-q", "-m", "hooks")
	fetched(t, top)
	return top
}

// putProgram writes the smallest module with a cmd/hatch, which arm builds: its
// one line says whose it is.
func putProgram(t *testing.T, top, who string) {
	t.Helper()
	put(t, top, "go.mod", "module armtest\n\ngo 1.21\n")
	put(t, top, "cmd/hatch/main.go", "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hatch of "+who+"\") }\n")
}

// fetched moves origin/main to HEAD, as a fetch of a main at HEAD would.
func fetched(t *testing.T, top string) {
	t.Helper()
	gitT(t, top, "update-ref", "refs/remotes/origin/main", "HEAD")
}

// putHook writes hooks/name in top as a program, as git would check it out,
// so the work tree's mode is the index's.
func putHook(t *testing.T, top, name, body string) {
	t.Helper()
	put(t, top, "hooks/"+name, body)
	must(t, os.Chmod(filepath.Join(top, "hooks", name), 0o755))
}

// commitAll commits every change of top as it stands, with no hook.
func commitAll(t *testing.T, top, msg string) {
	t.Helper()
	gitT(t, top, "add", "-A")
	gitT(t, top, "commit", "-q", "-m", msg)
}

// installedOf is the folder arm installs into: hatch-hooks in the clone's
// git dir, as git names it.
func installedOf(t *testing.T, top string) string {
	t.Helper()
	return filepath.Join(filepath.FromSlash(gitOut(t, top, "rev-parse", "--path-format=absolute", "--git-common-dir")), "hatch-hooks")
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
			// go-gitrun writes the folder as the OS names it, so on Windows the file holds backslashes, each
			// written doubled as git's config escapes one: read back as the folder's slash form, the form this
			// test names it in.
			vals = append(vals, filepath.ToSlash(strings.ReplaceAll(strings.TrimSpace(v), `\\`, `/`)))
		}
	}
	return strings.Join(vals, "\n")
}

// hooked runs git in dir as a person would, the hooks core.hooksPath names
// and all, with no config of the host's.
func hooked(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	env := gitenv.Repo(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.invalid")
	res, err := proc.Run(t.Context(), proc.Cmd{
		Path: gitPath, Args: append([]string{"-c", "commit.gpgsign=false"}, args...),
		Dir: dir, Env: env, Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain,
	})
	if err != nil || res.Code != 0 {
		t.Fatalf("git %v in %s: %v, exit %d\n%s%s", args, dir, err, res.Code, res.Stdout, res.Stderr)
	}
}

// exists is whether p is there.
func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// wantInstalled fails t unless the install holds name with body.
func wantInstalled(t *testing.T, top, name, body string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(installedOf(t, top), name))
	if err != nil || string(got) != body {
		t.Errorf("the installed %s is %q (%v), want %q", name, got, err, body)
	}
}

// TestArmInstallsMainsHooksAndArmedProvesIt: an unarmed clone is not armed,
// exit 1, with the fix; arm installs origin/main's hooks into the clone's
// git dir and points core.hooksPath there, over no value or the tracked
// folder; armed then answers 0, and arm again changes nothing.
func TestArmInstallsMainsHooksAndArmedProvesIt(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]string{"no value": "", "the tracked folder": "hooks"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			if before != "" {
				gitT(t, top, "config", "core.hooksPath", before)
			}
			if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, "run hatch hook arm") {
				t.Errorf("armed before arm: exit %d, want %d and the fix:\n%s", code, exitNotArmed, out)
			}
			at := installedOf(t, top)
			for i := range 2 {
				if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone || !strings.Contains(out, "armed:") {
					t.Fatalf("arm, run %d: exit %d:\n%s", i+1, code, out)
				}
				if got := hooksPathOf(t, top); got != filepath.ToSlash(at) {
					t.Errorf("arm, run %d: core.hooksPath is %q, want %q", i+1, got, filepath.ToSlash(at))
				}
			}
			gitDir := filepath.FromSlash(gitOut(t, top, "rev-parse", "--path-format=absolute", "--git-dir"))
			if filepath.Dir(at) != gitDir {
				t.Errorf("the install is %s, not in the git dir %s", at, gitDir)
			}
			wantInstalled(t, top, "pre-commit", mainPreCommit)
			wantInstalled(t, top, "pre-push", mainPrePush)
			if fi, err := os.Stat(filepath.Join(at, "pre-push")); err != nil || (runsByMode() && fi.Mode().Perm()&0o111 != 0o111) {
				t.Errorf("the installed pre-push is not a program: %v, %v", fi, err)
			}
			if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
				t.Errorf("armed after arm: exit %d:\n%s", code, out)
			}
		})
	}
}

// TestABranchsOwnHooksNeverRun: after arm, checking out, committing on and
// merging a branch whose hooks/ adds post-checkout and changes pre-commit
// runs neither, and the install stays origin/main's. The same checkout with
// the tracked folder runs the planted hook, so the row can see one run.
func TestABranchsOwnHooksNeverRun(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	gitT(t, top, "switch", "-q", "-c", "planted")
	putHook(t, top, "post-checkout", "#!/bin/sh\necho ran > post-checkout-ran\n")
	putHook(t, top, "pre-commit", "#!/bin/sh\necho ran > pre-commit-ran\nexit 0\n")
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/post-checkout", "hooks/pre-commit")
	gitT(t, top, "commit", "-q", "-m", "planted hooks")
	gitT(t, top, "switch", "-q", "main")

	hooked(t, top, "switch", "-q", "planted")
	hooked(t, top, "commit", "-q", "--allow-empty", "-m", "on the branch")
	hooked(t, top, "switch", "-q", "main")
	hooked(t, top, "merge", "-q", "--no-ff", "-m", "merged", "planted")
	for _, f := range []string{"post-checkout-ran", "pre-commit-ran"} {
		if exists(filepath.Join(top, f)) {
			t.Errorf("a hook the branch committed ran: %s is there", f)
		}
	}
	wantInstalled(t, top, "pre-commit", mainPreCommit)
	if exists(filepath.Join(installedOf(t, top), "post-checkout")) {
		t.Error("the branch's post-checkout is installed")
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
		t.Errorf("armed after the branch's checkout: exit %d:\n%s", code, out)
	}

	gitT(t, top, "config", "core.hooksPath", "hooks")
	gitT(t, top, "reset", "-q", "--hard", "refs/remotes/origin/main")
	hooked(t, top, "switch", "-q", "planted")
	if !exists(filepath.Join(top, "post-checkout-ran")) {
		t.Error("with the tracked folder, the branch's post-checkout did not run: the row cannot see a hook run")
	}
}

// TestArmAgainAfterMainMovesInstallsTheNewCopy: once origin/main changes a
// hook and drops another, armed answers not armed, naming the hook; arm
// installs the new copy whole, the dropped hook gone, and armed answers 0.
func TestArmAgainAfterMainMovesInstallsTheNewCopy(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	const moved = "#!/bin/sh\nexit 0\n# main's, moved\n"
	putHook(t, top, "pre-push", moved)
	gitT(t, top, "rm", "-q", "hooks/pre-commit")
	commitAll(t, top, "main moves")
	fetched(t, top)
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, "pre-push is not refs/remotes/origin/main's") {
		t.Errorf("armed after main moved: exit %d, want %d and pre-push named:\n%s", code, exitNotArmed, out)
	}
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm after main moved: exit %d:\n%s", code, out)
	}
	wantInstalled(t, top, "pre-push", moved)
	if exists(filepath.Join(installedOf(t, top), "pre-commit")) {
		t.Error("a hook main dropped is still installed")
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
		t.Errorf("armed after arm again: exit %d:\n%s", code, out)
	}
}

// TestArmFromALinkedWorktreeInstallsIntoTheClone: arm run at the top of a
// linked worktree installs into the clone's git dir and writes the clone's
// config, which every worktree shares; a commit in the worktree runs the
// installed pre-commit, and armed answers 0 in both.
func TestArmFromALinkedWorktreeInstallsIntoTheClone(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	const marks = "#!/bin/sh\necho ran > pre-commit-ran\nexit 0\n"
	putHook(t, top, "pre-commit", marks)
	commitAll(t, top, "a pre-commit that marks")
	fetched(t, top)
	wt := filepath.Join(t.TempDir(), "wt")
	gitT(t, top, "worktree", "add", "-q", "--detach", wt)
	if code, out := hookRun(t, wt, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm in a worktree: exit %d:\n%s", code, out)
	}
	if got, want := installedOf(t, wt), filepath.Join(filepath.FromSlash(gitOut(t, top, "rev-parse", "--path-format=absolute", "--git-dir")), "hatch-hooks"); got != want {
		t.Errorf("the worktree's install is %s, want the clone's %s", got, want)
	}
	wantInstalled(t, top, "pre-commit", marks)
	hooked(t, wt, "commit", "-q", "--allow-empty", "-m", "in the worktree")
	if !exists(filepath.Join(wt, "pre-commit-ran")) {
		t.Error("a commit in the worktree did not run the installed pre-commit")
	}
	for _, dir := range []string{top, wt} {
		if code, out := hookRun(t, dir, baseEnv(), "", "armed"); code != exitDone {
			t.Errorf("armed in %s: exit %d:\n%s", dir, code, out)
		}
	}
}

// TestArmNeverReplacesAnotherHooksPath: a core.hooksPath that holds another
// folder, or the tracked folder beside another value, is a refusal that
// writes nothing and installs nothing, and armed answers not armed.
func TestArmNeverReplacesAnotherHooksPath(t *testing.T) {
	t.Parallel()
	for name, values := range map[string][]string{
		"another folder":                 {".githooks"},
		"the tracked and another folder": {"hooks", ".githooks"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			for _, v := range values {
				gitT(t, top, "config", "--add", "core.hooksPath", v)
			}
			before := hooksPathOf(t, top)
			if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, `core.hooksPath is already ".githooks"`) || !strings.Contains(out, "never another value") {
				t.Errorf("arm: exit %d, want %d and the value named:\n%s", code, exitRefused, out)
			}
			if got := hooksPathOf(t, top); got != before {
				t.Errorf("a refused arm wrote core.hooksPath: %q, was %q", got, before)
			}
			if exists(installedOf(t, top)) {
				t.Error("a refused arm installed hooks")
			}
			if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, "alone") {
				t.Errorf("armed: exit %d, want %d:\n%s", code, exitNotArmed, out)
			}
		})
	}
}

// TestArmReadsTheWorktreesOwnConfig: with extensions.worktreeConfig on, a
// core.hooksPath in the worktree's own config, which git reads last and arm
// never writes, is a refusal of both.
func TestArmReadsTheWorktreesOwnConfig(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	gitT(t, top, "config", "extensions.worktreeConfig", "true")
	gitT(t, top, "config", "--worktree", "core.hooksPath", ".githooks")
	for _, verb := range []string{"arm", "armed"} {
		if code, out := hookRun(t, top, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "worktree's own config") {
			t.Errorf("%s: exit %d, want %d:\n%s", verb, code, exitRefused, out)
		}
	}
	if exists(installedOf(t, top)) {
		t.Error("a refused arm installed hooks")
	}
}

// TestArmAndArmedRefuseAVariableThatRedirectsGit: GIT_DIR, GIT_WORK_TREE,
// GIT_COMMON_DIR and any GIT_CONFIG name but GIT_CONFIG_GLOBAL and
// GIT_CONFIG_NOSYSTEM, in any case, are each a refusal of both, naming the
// variable, and arm writes nothing.
func TestArmAndArmedRefuseAVariableThatRedirectsGit(t *testing.T) {
	t.Parallel()
	for _, kv := range []string{"GIT_DIR=/elsewhere/.git", "GIT_WORK_TREE=/elsewhere", "GIT_COMMON_DIR=/elsewhere", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_PARAMETERS='core.hookspath'='x'", "GIT_CONFIG=/elsewhere/config", "Git_Config_System=/elsewhere/config"} {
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

// TestArmAndArmedRunUnderACredentialEnvironment: with no system config, no
// prompt, fake tokens and GIT_CONFIG_GLOBAL naming the null device, or a file
// that sets a credential helper and a core.hooksPath, arm installs and armed
// answers 0.
func TestArmAndArmedRunUnderACredentialEnvironment(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"the null device": "",
		"a file with a credential helper and a hooks path": "[credential]\n\thelper = fake\n[core]\n\thooksPath = /elsewhere\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			global := os.DevNull
			if body != "" {
				dir := t.TempDir()
				put(t, dir, "gitconfig", body)
				global = filepath.Join(dir, "gitconfig")
			}
			env := append(baseEnv(), "GIT_CONFIG_GLOBAL="+global, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GH_TOKEN=fake", "GITHUB_TOKEN=fake")
			for _, verb := range []string{"arm", "armed"} {
				if code, out := hookRun(t, top, env, "", verb); code != exitDone {
					t.Fatalf("%s: exit %d, want %d:\n%s", verb, code, exitDone, out)
				}
			}
			wantInstalled(t, top, "pre-push", mainPrePush)
		})
	}
}

// TestArmAndArmedRefuseAGlobalConfig: a GIT_CONFIG_GLOBAL, in any case, whose
// file sets a hook's command or event or includes a file, or which names no
// absolute path to a readable file outside the work tree, is a refusal of
// both, saying why, and arm writes and installs nothing.
func TestArmAndArmedRefuseAGlobalConfig(t *testing.T) {
	t.Parallel()
	file := func(body string) func(*testing.T, string) string {
		return func(t *testing.T, _ string) string {
			dir := t.TempDir()
			put(t, dir, "gitconfig", body)
			return filepath.Join(dir, "gitconfig")
		}
	}
	value := func(v string) func(*testing.T, string) string {
		return func(*testing.T, string) string { return v }
	}
	const command = "[hook \"x\"]\n\tcommand = true\n"
	cases := map[string]struct {
		variable string
		global   func(t *testing.T, top string) string
		want     string
	}{
		"a hook's command": {"GIT_CONFIG_GLOBAL", file(command), "sets hook.x.command"},
		"a hook's event":   {"GIT_CONFIG_GLOBAL", file("[hook \"x\"]\n\tevent = pre-push\n"), "sets hook.x.event"},
		"an include":       {"GIT_CONFIG_GLOBAL", file("[include]\n\tpath = other\n"), "sets include.path"},
		"a conditional include": {"GIT_CONFIG_GLOBAL", file("[includeIf \"onbranch:x\"]\n\tpath = other\n"),
			"sets includeif.onbranch:x.path"},
		"a refused setting after an allowed one": {"GIT_CONFIG_GLOBAL", file("[credential]\n\thelper = fake\n" + command),
			"sets hook.x.command"},
		"the name in another case": {"Git_Config_Global", file(command), "sets hook.x.command"},
		"an empty value":           {"GIT_CONFIG_GLOBAL", value(""), "is not an absolute path"},
		"a relative path":          {"GIT_CONFIG_GLOBAL", value("gitconfig"), "is not an absolute path"},
		"no file": {"GIT_CONFIG_GLOBAL", func(t *testing.T, _ string) string { return filepath.Join(t.TempDir(), "none") },
			"cannot be read"},
		"a folder": {"GIT_CONFIG_GLOBAL", func(t *testing.T, _ string) string { return t.TempDir() }, "is not a file"},
		"a file in the work tree": {"GIT_CONFIG_GLOBAL", func(t *testing.T, top string) string {
			put(t, top, "sub/gitconfig", "")
			return filepath.Join(top, "sub", "gitconfig")
		}, "is in the work tree"},
		"a link in the work tree": {"GIT_CONFIG_GLOBAL", func(t *testing.T, top string) string {
			link := filepath.Join(top, "gitconfig")
			if err := os.Symlink(file("")(t, top), link); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
			return link
		}, "is in the work tree"},
		"a link into the work tree": {"GIT_CONFIG_GLOBAL", func(t *testing.T, top string) string {
			put(t, top, "gitconfig", "")
			link := filepath.Join(t.TempDir(), "gitconfig")
			if err := os.Symlink(filepath.Join(top, "gitconfig"), link); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
			return link
		}, "is in the work tree"},
		"a file git cannot parse": {"GIT_CONFIG_GLOBAL", file("[\n"), "git cannot read"},
		"a file in another clone": {"GIT_CONFIG_GLOBAL", func(t *testing.T, _ string) string {
			other := t.TempDir()
			gitT(t, other, "init", "-q")
			put(t, other, "gitconfig", "")
			return filepath.Join(other, "gitconfig")
		}, "is in a git work tree"},
		"a file in a sibling worktree": {"GIT_CONFIG_GLOBAL", func(t *testing.T, top string) string {
			sibling := filepath.Join(t.TempDir(), "sibling")
			gitT(t, top, "worktree", "add", "-q", "--detach", sibling)
			put(t, sibling, "gitconfig", "")
			return filepath.Join(sibling, "gitconfig")
		}, "is in a git work tree"},
		"a file under a .git git cannot read": {"GIT_CONFIG_GLOBAL", func(t *testing.T, _ string) string {
			other := t.TempDir()
			put(t, other, ".git", "gitdir: "+filepath.Join(other, "nowhere")+"\n")
			put(t, other, "sub/gitconfig", "")
			return filepath.Join(other, "sub", "gitconfig")
		}, "is in a git work tree"},
		"a link into another clone": {"GIT_CONFIG_GLOBAL", func(t *testing.T, _ string) string {
			other := t.TempDir()
			gitT(t, other, "init", "-q")
			put(t, other, "gitconfig", "")
			link := filepath.Join(t.TempDir(), "gitconfig")
			if err := os.Symlink(filepath.Join(other, "gitconfig"), link); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
			return link
		}, "is in a git work tree"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			env := append(baseEnv(), c.variable+"="+c.global(t, top))
			for _, verb := range []string{"arm", "armed"} {
				code, out := hookRun(t, top, env, "", verb)
				if code != exitRefused || !strings.Contains(out, c.variable+" names") || !strings.Contains(out, c.want) {
					t.Errorf("%s: exit %d, want %d, the variable and %q:\n%s", verb, code, exitRefused, c.want, out)
				}
			}
			if got := hooksPathOf(t, top); got != "" {
				t.Errorf("a refused arm wrote core.hooksPath %q", got)
			}
			if exists(installedOf(t, top)) {
				t.Error("a refused arm installed hooks")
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

// TestArmAndArmedRefuseARefWhoseHooksAreNotFiles: a ref that names no commit,
// a hooks folder it lacks, and one that holds a link, a folder or a
// submodule, or no pre-push committed as a program, are each a refusal of
// both, and arm writes and installs nothing. The work tree is never read:
// each is planted in the ref alone.
func TestArmAndArmedRefuseARefWhoseHooksAreNotFiles(t *testing.T) {
	t.Parallel()
	cacheinfo := func(t *testing.T, top, mode, oid, path string) {
		gitT(t, top, "update-index", "--add", "--cacheinfo", mode+","+oid+","+path)
		gitT(t, top, "commit", "-q", "-m", "planted")
		fetched(t, top)
	}
	cases := map[string]struct {
		plant func(t *testing.T, top string)
		args  []string
		want  string
	}{
		"a ref that names no commit": {func(t *testing.T, top string) {}, []string{"--from", "refs/remotes/origin/nope"},
			"refs/remotes/origin/nope names no commit here"},
		"a folder the ref lacks": {func(t *testing.T, top string) {}, []string{"--hooks", "nope"},
			"refs/remotes/origin/main has no folder nope"},
		"a link": {func(t *testing.T, top string) {
			cacheinfo(t, top, "120000", gitOut(t, top, "rev-parse", "HEAD:hooks/pre-push"), "hooks/link")
		}, nil, "hooks/link of refs/remotes/origin/main is committed with mode 120000"},
		"a submodule": {func(t *testing.T, top string) {
			cacheinfo(t, top, "160000", gitOut(t, top, "rev-parse", "HEAD"), "hooks/sub")
		}, nil, "hooks/sub of refs/remotes/origin/main is committed with mode 160000"},
		"a folder": {func(t *testing.T, top string) {
			put(t, top, "hooks/inner/x", "x\n")
			commitAll(t, top, "a folder")
			fetched(t, top)
		}, nil, "hooks/inner of refs/remotes/origin/main is committed with mode 040000"},
		"no pre-push": {func(t *testing.T, top string) {
			gitT(t, top, "rm", "-q", "hooks/pre-push")
			commitAll(t, top, "no pre-push")
			fetched(t, top)
		}, nil, "hooks/pre-push is not committed in refs/remotes/origin/main"},
		"pre-push as a plain file": {func(t *testing.T, top string) {
			gitT(t, top, "update-index", "--chmod=-x", "hooks/pre-push")
			gitT(t, top, "commit", "-q", "-m", "not a program")
			fetched(t, top)
		}, nil, "hooks/pre-push of refs/remotes/origin/main is committed with mode 100644, not 100755"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			c.plant(t, top)
			for _, verb := range []string{"arm", "armed"} {
				if code, out := hookRun(t, top, baseEnv(), "", append([]string{verb}, c.args...)...); code != exitRefused || !strings.Contains(out, c.want) {
					t.Errorf("%s: exit %d, want %d and %q:\n%s", verb, code, exitRefused, c.want, out)
				}
			}
			if got := hooksPathOf(t, top); got != "" {
				t.Errorf("a refused arm wrote core.hooksPath %q", got)
			}
			if exists(installedOf(t, top)) {
				t.Error("a refused arm installed hooks")
			}
		})
	}
}

// TestArmedProvesTheInstallIsTheRefs: after arm, an installed hook changed,
// removed, added or made a plain file is not armed, exit 1, naming it; an
// install that is a link, or holds a folder, is a refusal of both.
func TestArmedProvesTheInstallIsTheRefs(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		plant func(t *testing.T, at string)
		code  int
		want  string
	}{
		"a hook changed": {func(t *testing.T, at string) {
			must(t, os.WriteFile(filepath.Join(at, "pre-push"), []byte("#!/bin/sh\n"), 0o755))
		}, exitNotArmed, "/pre-push is not refs/remotes/origin/main's"},
		"a hook removed": {func(t *testing.T, at string) { must(t, os.Remove(filepath.Join(at, "pre-commit"))) },
			exitNotArmed, "/pre-commit is not installed"},
		"a hook added": {func(t *testing.T, at string) {
			must(t, os.WriteFile(filepath.Join(at, "post-checkout"), []byte("#!/bin/sh\n"), 0o755))
		}, exitNotArmed, "/post-checkout is installed, and refs/remotes/origin/main does not hold it"},
		"a folder in it": {func(t *testing.T, at string) { must(t, os.Mkdir(filepath.Join(at, "inner"), 0o700)) },
			exitRefused, "/inner is a link or not a regular file"},
		"a link for it": {func(t *testing.T, at string) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			must(t, os.Rename(at, elsewhere))
			link(t, elsewhere, at)
		}, exitRefused, "hatch-hooks is a link or not a folder"},
	}
	if runsByMode() {
		cases["a hook made a plain file"] = struct {
			plant func(t *testing.T, at string)
			code  int
			want  string
		}{func(t *testing.T, at string) { must(t, os.Chmod(filepath.Join(at, "pre-push"), 0o644)) },
			exitNotArmed, "/pre-push has mode -rw-r--r--, and refs/remotes/origin/main commits it as a program"}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := armTree(t)
			if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
				t.Fatalf("arm: exit %d:\n%s", code, out)
			}
			c.plant(t, installedOf(t, top))
			if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != c.code || !strings.Contains(out, c.want) {
				t.Errorf("armed: exit %d, want %d and %q:\n%s", code, c.code, c.want, out)
			}
			if c.code == exitRefused {
				if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, c.want) {
					t.Errorf("arm: exit %d, want %d and %q:\n%s", code, exitRefused, c.want, out)
				}
			}
		})
	}
}

// TestArmTakesAnotherHooksFolderAndRef: --hooks and --from name the folder
// and the ref, installed and proved as given; a folder outside the tree's
// rule, a ref that is a flag or empty, and an argument are the usage.
func TestArmTakesAnotherHooksFolderAndRef(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	must(t, os.MkdirAll(filepath.Join(top, "tools"), 0o700))
	gitT(t, top, "mv", "hooks", "tools/githooks")
	gitT(t, top, "commit", "-q", "-m", "moved")
	gitT(t, top, "update-ref", "refs/remotes/upstream/trunk", "HEAD")
	args := []string{"--hooks", "tools/githooks", "--from", "refs/remotes/upstream/trunk"}
	if code, out := hookRun(t, top, baseEnv(), "", append([]string{"arm"}, args...)...); code != exitDone {
		t.Fatalf("arm %q: exit %d:\n%s", args, code, out)
	}
	wantInstalled(t, top, "pre-push", mainPrePush)
	if code, out := hookRun(t, top, baseEnv(), "", append([]string{"armed"}, args...)...); code != exitDone {
		t.Errorf("armed %q: exit %d:\n%s", args, code, out)
	}
	for _, args := range [][]string{{"arm", "x"}, {"arm", "--hooks", "../x"}, {"arm", "--hooks", "/x"}, {"armed", "--hooks", "."}, {"armed", "--hooks", "a//b"}, {"arm", "--from", "-x"}, {"armed", "--from", ""}, {"arm", "--nope"}} {
		if code, out := hookRun(t, top, baseEnv(), "", args...); code != exitUsage || !strings.Contains(out, "usage:") {
			t.Errorf("%q: exit %d, want %d and the usage:\n%s", args, code, exitUsage, out)
		}
	}
}

// TestArmAndArmedRefuseAnIncludeThatSetsHooksPath: an include.path or an
// includeIf.*.path in the clone's own config or the worktree's is a refusal
// of both, as git reads the included file and git config with a scope does
// not: a file a branch commits could set core.hooksPath after arm's value.
// An include added after arm turns armed from 0 to a refusal, and a refused
// arm writes nothing.
func TestArmAndArmedRefuseAnIncludeThatSetsHooksPath(t *testing.T) {
	t.Parallel()
	t.Run("a shared file included after arm", func(t *testing.T) {
		t.Parallel()
		top := armTree(t)
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
			t.Fatalf("arm: exit %d:\n%s", code, out)
		}
		put(t, top, "shared.gitconfig", "[core]\n\thooksPath = hooks\n")
		gitT(t, top, "config", "--local", "include.path", "../shared.gitconfig")
		for _, verb := range []string{"armed", "arm"} {
			if code, out := hookRun(t, top, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "the clone's own config includes another file (include.path)") {
				t.Errorf("%s with an include: exit %d, want %d and the include named:\n%s", verb, code, exitRefused, out)
			}
		}
	})
	t.Run("an includeIf for one branch before arm", func(t *testing.T) {
		t.Parallel()
		top := armTree(t)
		gitT(t, top, "config", "--local", "includeIf.onbranch:topic.path", "../shared.gitconfig")
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, "includeif.onbranch:topic.path") {
			t.Errorf("arm with an includeIf: exit %d, want %d and the include named:\n%s", code, exitRefused, out)
		}
		if got := hooksPathOf(t, top); got != "" {
			t.Errorf("a refused arm wrote core.hooksPath %q", got)
		}
		if exists(installedOf(t, top)) {
			t.Error("a refused arm installed hooks")
		}
	})
	t.Run("an include in the worktree's own config", func(t *testing.T) {
		t.Parallel()
		top := armTree(t)
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
			t.Fatalf("arm: exit %d:\n%s", code, out)
		}
		gitT(t, top, "config", "extensions.worktreeConfig", "true")
		gitT(t, top, "config", "--worktree", "include.path", "../shared.gitconfig")
		for _, verb := range []string{"armed", "arm"} {
			if code, out := hookRun(t, top, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "this worktree's own config includes another file") {
				t.Errorf("%s with a worktree include: exit %d, want %d:\n%s", verb, code, exitRefused, out)
			}
		}
	})
}

// TestArmAndArmedRefuseAHookSetInTheCloneConfig: a hook.<name>.command or
// .event in the clone's own config or the worktree's is a refusal of both,
// as git 2.54 and later run it beside the install and armed would answer 0.
// A hook set after arm turns armed from 0 to a refusal, and a refused arm
// writes nothing.
func TestArmAndArmedRefuseAHookSetInTheCloneConfig(t *testing.T) {
	t.Parallel()
	t.Run("a command in the clone's config after arm", func(t *testing.T) {
		t.Parallel()
		top := armTree(t)
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
			t.Fatalf("arm: exit %d:\n%s", code, out)
		}
		gitT(t, top, "config", "--local", "hook.x.command", "true")
		for _, verb := range []string{"armed", "arm"} {
			if code, out := hookRun(t, top, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "the clone's own config sets hook.x.command") {
				t.Errorf("%s with a hook in the clone's config: exit %d, want %d and the hook named:\n%s", verb, code, exitRefused, out)
			}
		}
	})
	t.Run("an event in the clone's config before arm", func(t *testing.T) {
		t.Parallel()
		top := armTree(t)
		gitT(t, top, "config", "--local", "hook.x.event", "pre-push")
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, "the clone's own config sets hook.x.event") {
			t.Errorf("arm with a hook event: exit %d, want %d and the hook named:\n%s", code, exitRefused, out)
		}
		if got := hooksPathOf(t, top); got != "" {
			t.Errorf("a refused arm wrote core.hooksPath %q", got)
		}
		if exists(installedOf(t, top)) {
			t.Error("a refused arm installed hooks")
		}
	})
	t.Run("a command in the worktree's own config", func(t *testing.T) {
		t.Parallel()
		top := armTree(t)
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
			t.Fatalf("arm: exit %d:\n%s", code, out)
		}
		gitT(t, top, "config", "extensions.worktreeConfig", "true")
		gitT(t, top, "config", "--worktree", "hook.x.command", "true")
		for _, verb := range []string{"armed", "arm"} {
			if code, out := hookRun(t, top, baseEnv(), "", verb); code != exitRefused || !strings.Contains(out, "this worktree's own config sets hook.x.command") {
				t.Errorf("%s with a hook in the worktree's config: exit %d, want %d and the hook named:\n%s", verb, code, exitRefused, out)
			}
		}
	})
}

// TestAFailedSwapKeepsTheLastInstall: when the fresh folder cannot take the
// install's place, the last install is put back where core.hooksPath names
// it, whole, and nothing is left beside it.
func TestAFailedSwapKeepsTheLastInstall(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	installed := installedOf(t, top)
	a := &arming{installed: installed, rename: func(from, to string) error {
		if to == installed && strings.Contains(filepath.Base(from), ".new-") {
			return errors.New("the swap fails")
		}
		return os.Rename(from, to)
	}}
	if err := a.install([]hookFile{{name: "pre-push", exec: true, body: []byte("#!/bin/sh\nexit 1\n# new\n")}}); err == nil || !strings.Contains(err.Error(), "the swap fails") {
		t.Fatalf("install with a failing swap: %v, want the swap's error", err)
	}
	wantInstalled(t, top, "pre-push", mainPrePush)
	wantInstalled(t, top, "pre-commit", mainPreCommit)
	entries, err := os.ReadDir(filepath.Dir(installed))
	must(t, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "hatch-hooks.") {
			t.Errorf("%s is left beside the install", e.Name())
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

// TestArmBuildsTheHatchOfTheRefAndArmedProvesItsCommit: arm builds cmd/hatch at
// the ref's commit into the install, beside the hooks, and records the commit;
// the built program is the ref's and never the work tree's; armed refuses an
// install built from an older commit, a missing program, a missing record; a
// ref whose hatch does not build installs nothing.
func TestArmBuildsTheHatchOfTheRefAndArmedProvesItsCommit(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	// The work tree's own cmd/hatch differs from origin/main's, and is never what is built.
	putProgram(t, top, "the branch's")
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	at := installedOf(t, top)
	built := filepath.Join(at, binaryName())
	res, err := proc.Run(t.Context(), proc.Cmd{Path: built, Dir: top, Env: os.Environ(), Timeout: time.Minute, MaxOutput: 1 << 16, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 || !strings.Contains(string(res.Stdout), "hatch of main's") {
		t.Fatalf("the installed hatch printed %q (%v), want the ref's", res.Stdout, err)
	}
	wantInstalled(t, top, shaName, gitOut(t, top, "rev-parse", "refs/remotes/origin/main")+"\n")
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
		t.Fatalf("armed after arm: exit %d:\n%s", code, out)
	}
	// origin/main moves: the install is built from an older commit.
	putProgram(t, top, "the next")
	commitAll(t, top, "next")
	fetched(t, top)
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, "was built from") {
		t.Errorf("armed with origin/main moved: exit %d, want %d and a stale build:\n%s", code, exitNotArmed, out)
	}
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
		t.Fatalf("arm again: exit %d:\n%s", code, out)
	}
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
		t.Errorf("armed after the second arm: exit %d:\n%s", code, out)
	}
	must(t, os.Remove(filepath.Join(at, shaName)))
	if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitNotArmed || !strings.Contains(out, shaName+" is not there") {
		t.Errorf("armed with no record: exit %d:\n%s", code, out)
	}
}

// TestArmWithAHatchThatDoesNotBuildInstallsNothing: a ref with no buildable
// cmd/hatch is exit 2, and the install is not made.
func TestArmWithAHatchThatDoesNotBuildInstallsNothing(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	put(t, top, "cmd/hatch/main.go", "package main\n\nfunc main() { notDeclared() }\n")
	commitAll(t, top, "broken")
	fetched(t, top)
	if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitRefused || !strings.Contains(out, "cannot be built") {
		t.Errorf("arm of a hatch that does not build: exit %d, want %d:\n%s", code, exitRefused, out)
	}
	if exists(installedOf(t, top)) {
		t.Errorf("an install was made for a hatch that does not build")
	}
}

// TestAnInstallOfANewerHatchIsNamedNotReadAsStray: arm records the version of the hatch that armed the clone. An
// older hatch's armed that finds a newer version beside a name it does not know says which hatch armed the clone and
// which this is, and its arm refuses to write over that install with the same words, so the two stop fighting. A name
// nobody's version explains, in an install of this hatch or an older one, is still a stray hook.
func TestAnInstallOfANewerHatchIsNamedNotReadAsStray(t *testing.T) {
	t.Parallel()
	plant := func(t *testing.T, version string, files ...string) (top, at string) {
		t.Helper()
		top = armTree(t)
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
			t.Fatalf("arm: exit %d:\n%s", code, out)
		}
		at = installedOf(t, top)
		if got := string(mustRead(t, filepath.Join(at, versionName))); got != selfVersion()+"\n" {
			t.Fatalf("arm recorded the version %q, want %q", got, selfVersion()+"\n")
		}
		if version != "" {
			must(t, os.WriteFile(filepath.Join(at, versionName), []byte(version+"\n"), 0o644))
		}
		for _, f := range files {
			must(t, os.WriteFile(filepath.Join(at, f), []byte("future\n"), 0o644))
		}
		return top, at
	}
	t.Run("a newer install's file is named", func(t *testing.T) {
		t.Parallel()
		top, _ := plant(t, "v9.0.0", "hatch.future")
		code, out := hookRun(t, top, baseEnv(), "", "armed")
		want := "armed by hatch v9.0.0, this is " + selfVersion()
		if code != exitNotArmed || !strings.Contains(out, want) || strings.Contains(out, "does not hold it") {
			t.Errorf("armed: exit %d, want %d and %q, and no stray hook:\n%s", code, exitNotArmed, want, out)
		}
	})
	t.Run("arm refuses to write over a newer install", func(t *testing.T) {
		t.Parallel()
		top, at := plant(t, "v9.0.0", "hatch.future")
		code, out := hookRun(t, top, baseEnv(), "", "arm")
		want := "armed by hatch v9.0.0, this is " + selfVersion()
		if code != exitRefused || !strings.Contains(out, want) {
			t.Errorf("arm: exit %d, want %d and %q:\n%s", code, exitRefused, want, out)
		}
		if got := string(mustRead(t, filepath.Join(at, versionName))); got != "v9.0.0\n" {
			t.Errorf("arm wrote over the newer install: its version is now %q", got)
		}
		if !exists(filepath.Join(at, "hatch.future")) {
			t.Error("arm wrote over the newer install: its file is gone")
		}
	})
	t.Run("a stray in an install of this hatch is a stray", func(t *testing.T) {
		t.Parallel()
		top, _ := plant(t, "", "post-checkout")
		code, out := hookRun(t, top, baseEnv(), "", "armed")
		if code != exitNotArmed || !strings.Contains(out, "/post-checkout is installed, and refs/remotes/origin/main does not hold it") || strings.Contains(out, "armed by hatch") {
			t.Errorf("armed: exit %d, want %d and a stray hook:\n%s", code, exitNotArmed, out)
		}
	})
	t.Run("a stray in an older install is a stray, and arm replaces that install", func(t *testing.T) {
		t.Parallel()
		top, at := plant(t, "v0.1.0", "post-checkout")
		code, out := hookRun(t, top, baseEnv(), "", "armed")
		if code != exitNotArmed || !strings.Contains(out, "does not hold it") || strings.Contains(out, "armed by hatch") {
			t.Errorf("armed: exit %d, want %d and a stray hook:\n%s", code, exitNotArmed, out)
		}
		if code, out := hookRun(t, top, baseEnv(), "", "arm"); code != exitDone {
			t.Fatalf("arm over an older install: exit %d:\n%s", code, out)
		}
		if got := string(mustRead(t, filepath.Join(at, versionName))); got != selfVersion()+"\n" {
			t.Errorf("the install's version is %q after arm, want %q", got, selfVersion()+"\n")
		}
		if code, out := hookRun(t, top, baseEnv(), "", "armed"); code != exitDone {
			t.Errorf("armed after arm: exit %d:\n%s", code, out)
		}
	})
}
