package hook

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/testgit"
)

const zero = "0000000000000000000000000000000000000000"

// TestMain makes the test binary the stand-in task when its first argument is
// standin-task, as a hook runs it.
func TestMain(m *testing.M) {
	// A test that goes through git installs this binary as the armed hatch, and its hook starts it as hatch.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		selfVersion = func() string { return "v0.99.0" }
		os.Exit(Run(context.Background(), ".", os.Environ(), os.Args[2:], os.Stdin, os.Stdout, os.Stderr)) //nolint:forbidigo // here the test binary is the program
	}
	if len(os.Args) > 2 && os.Args[1] == "standin-task" {
		os.Exit(standin(os.Args[2], os.Args[3:]))
	}
	// Every test is the same hatch, whatever build info the test binary has.
	selfVersion = func() string { return "v0.19.0" }
	code := m.Run()
	if hatchDir != "" {
		os.RemoveAll(hatchDir)
	}
	os.Exit(code)
}

// standin is the task a test's hook runs: it reads its config, a file of
// key=value lines, and acts on the tier, its first argument. It logs one line
// a call, "<tier> NAME=value... @top" (or @elsewhere when the folder it runs
// in is not the config's root), and writes its whole environment to envlog.
// A tier named in kill ends itself, hang waits an hour, big writes past the
// hook's output cap, all before it logs; a tier named in fail, or any tier
// while the file red names holds "red", exits with exit's code (1 by default).
func standin(cfgPath string, args []string) int {
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "stand-in: no config:", err)
		return 97
	}
	cfg := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			cfg[k] = v
		}
	}
	tier := strings.Join(args, " ")
	in := func(key string) bool { return slices.Contains(strings.Fields(cfg[key]), tier) }
	switch {
	case in("kill"):
		p, err := os.FindProcess(os.Getpid())
		if err == nil {
			_ = p.Kill()
		}
		return 96
	case in("hang"):
		<-time.After(time.Hour)
		return 95
	case in("big"):
		chunk := bytes.Repeat([]byte("x"), 1<<20)
		for written := 0; written <= maxOutput; written += len(chunk) {
			if _, err := os.Stdout.Write(chunk); err != nil {
				return 94
			}
		}
		return 0
	}
	line := tier
	if name := cfg["cat"]; name != "" {
		b, _ := os.ReadFile(name)
		line += " " + name + "=" + strings.TrimSpace(string(b))
	}
	for _, name := range strings.Fields(cfg["show"]) {
		v, _ := os.LookupEnv(name)
		line += " " + name + "=" + v
	}
	where := "@elsewhere"
	if wd, err := os.Getwd(); err == nil {
		a, errA := os.Stat(wd)
		r, errR := os.Stat(cfg["root"])
		if errA == nil && errR == nil && os.SameFile(a, r) {
			where = "@top"
		}
	}
	f, err := os.OpenFile(cfg["log"], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 93
	}
	fmt.Fprintln(f, line+" "+where)
	if wd, err := os.Getwd(); err == nil && cfg["wdlog"] != "" {
		if err := os.WriteFile(cfg["wdlog"], []byte(wd), 0o600); err != nil {
			return 91
		}
	}
	f.Close()
	if cfg["envlog"] != "" {
		if err := os.WriteFile(cfg["envlog"], []byte(strings.Join(os.Environ(), "\n")), 0o600); err != nil {
			return 92
		}
	}
	code := 1
	if cfg["exit"] != "" {
		code, _ = strconv.Atoi(cfg["exit"])
	}
	if in("fail") {
		fmt.Println("stand-in: " + tier + " fails")
		return code
	}
	if cfg["red"] != "" {
		if b, err := os.ReadFile(cfg["red"]); err == nil && strings.TrimSpace(string(b)) == "red" {
			fmt.Println("stand-in: " + tier + " is red: planted red")
			return code
		}
	}
	// fmt stands in for gofmt, whose every line on stdout is a file it would change: green, it says nothing.
	if tier != "fmt" {
		fmt.Println("stand-in: " + tier + " is green") //nolint:forbidigo // a stand-in program writes its own stdout
	}
	return 0
}

// standinCfg is what a test asks of the stand-in.
type standinCfg struct {
	show   []string // the variables each call logs, in order
	envlog bool     // the whole environment is written to a file
	fail   []string // the tiers that fail
	exit   int      // their code, 1 when 0
	hang   []string
	kill   []string
	big    []string
	red    string // a file of the tree the stand-in runs in that, holding "red", fails every tier
	cat    string // a file of the tree the stand-in runs in, logged as name=its text
	wd     bool   // the folder each call runs in is written to tree.wdlog
}

// tree is a test's repository: its top, the stand-in's config and log, and the
// commits made.
type tree struct {
	top, cfg, log, envlog, wdlog string
	first, second                string
}

// newTree is a repository on branch topic with the hook sources hooks/pre-push
// and tools.mod committed, core.hooksPath at hooks, and two commits: first,
// which refs/heads/main names, and second, HEAD. The stand-in's config is cfg.
func newTree(t *testing.T, cfg standinCfg) tree {
	t.Helper()
	tr := tree{top: t.TempDir()}
	gittest.Init(t, tr.top, "-b", "topic")
	put(t, tr.top, "hooks/pre-push", "the hook\n")
	put(t, tr.top, "tools.mod", "the pin\n")
	put(t, tr.top, "a.txt", "one\n")
	gitT(t, tr.top, "add", "-A")
	gitT(t, tr.top, "commit", "-q", "-m", "one")
	tr.first = gitOut(t, tr.top, "rev-parse", "HEAD")
	gitT(t, tr.top, "update-ref", "refs/heads/main", tr.first)
	put(t, tr.top, "a.txt", "two\n")
	gitT(t, tr.top, "commit", "-q", "-am", "two")
	tr.second = gitOut(t, tr.top, "rev-parse", "HEAD")
	gitT(t, tr.top, "config", "core.hooksPath", "hooks")
	put(t, tr.top, ".git/info/exclude", ".tools\n")
	tr.writeCfg(t, cfg)
	return tr
}

// writeCfg writes the stand-in's config outside the tree, so git sees none of it.
func (tr *tree) writeCfg(t *testing.T, cfg standinCfg) {
	t.Helper()
	side := t.TempDir()
	tr.cfg = filepath.Join(side, "cfg")
	tr.log = filepath.Join(side, "calls")
	body := "log=" + tr.log + "\nroot=" + tr.top + "\nshow=" + strings.Join(cfg.show, " ") +
		"\nfail=" + strings.Join(cfg.fail, " ") + "\nhang=" + strings.Join(cfg.hang, " ") +
		"\nkill=" + strings.Join(cfg.kill, " ") + "\nbig=" + strings.Join(cfg.big, " ") + "\nred=" + cfg.red + "\ncat=" + cfg.cat + "\n"
	if cfg.exit != 0 {
		body += "exit=" + strconv.Itoa(cfg.exit) + "\n"
	}
	if cfg.wd {
		tr.wdlog = filepath.Join(side, "wd")
		body += "wdlog=" + tr.wdlog + "\n"
	}
	if cfg.envlog {
		tr.envlog = filepath.Join(side, "env")
		body += "envlog=" + tr.envlog + "\n"
	}
	if err := os.WriteFile(tr.cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// task is the stand-in's argv for tier, the test binary by its absolute path.
func (tr tree) task(t *testing.T, tier string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{exe, "standin-task", tr.cfg, tier}
}

// calls is the stand-in's log, one call a line, or nil when it never ran.
func (tr tree) calls(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(tr.log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// baseEnv is the test's environment less every variable that names a repository.
func baseEnv() []string { return gitenv.Repo(os.Environ()) }

// hookRun runs hatch hook in dir with environ and stdin, as git would, and is its code and what it printed.
func hookRun(t *testing.T, dir string, environ []string, stdin string, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := Run(t.Context(), dir, environ, args, strings.NewReader(stdin), &out, &out)
	return code, out.String()
}

// prePush runs pre-push in tr for a push of sha to each of refs, with --sources tools.mod and flags.
func (tr tree) prePush(t *testing.T, sha string, refs []string, flags ...string) (int, string) {
	t.Helper()
	var stdin strings.Builder
	for _, ref := range refs {
		stdin.WriteString("refs/heads/x " + sha + " " + ref + " " + zero + "\n")
	}
	args := append(append([]string{"pre-push", "--remote=origin", "--url=https://example.invalid/r.git", "--sources", "tools.mod"}, flags...), "--")
	return hookRun(t, tr.top, baseEnv(), stdin.String(), append(args, tr.task(t, "pre-push")...)...)
}

// TestTheHookCommandRefusesWhatItDoesNotUnderstand: a hook it does not know,
// git's arguments given bare, a flag of the other hook's or of none,
// no task, and a flag value outside its rule are each the usage, exit 2, and
// run nothing.
func TestTheHookCommandRefusesWhatItDoesNotUnderstand(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	task := tr.task(t, "x")
	with := func(head ...string) []string { return append(append(head, "--"), task...) }
	// push is a pre-push line that is right but for what head adds, or leaves out of --sources.
	push := func(head ...string) []string {
		return with(append([]string{"pre-push", "--remote=origin", "--url=u"}, head...)...)
	}
	cases := map[string][]string{
		"nothing":                       nil,
		"another hook":                  with("post-commit"),
		"pre-commit with an argument":   with("pre-commit", "x"),
		"pre-push with a bare argument": push("--sources", "tools.mod", "a"),
		"pre-push with no --remote":     with("pre-push", "--url=u", "--sources", "tools.mod"),
		"pre-push with no --url":        with("pre-push", "--remote=origin", "--sources", "tools.mod"),
		"both of git's read as flags":   with("pre-push", "--tools=x", "--isolated", "--sources", "tools.mod"),
		"a remote named --":             {"pre-push", "--", "u", "--sources", "tools.mod"},
		"pre-commit with --remote":      with("pre-commit", "--remote=origin"),
		"no --":                         {"pre-commit"},
		"no task":                       {"pre-commit", "--"},
		"pre-push with no --sources":    push(),
		"pre-commit with --sources":     with("pre-commit", "--sources", "tools.mod"),
		"pre-commit with --full-when":   with("pre-commit", "--full-when", "refs/heads/main"),
		"pre-commit with --isolated":    with("pre-commit", "--isolated"),
		"pre-commit with --merges-into": with("pre-commit", "--merges-into", "main"),
		"pre-commit with --prepare":     with("pre-commit", "--prepare", "prep"),
		"--merges-into of an option":    push("--sources", "tools.mod", "--merges-into", "--all"),
		"a flag of none":                push("--sources", "tools.mod", "--nope"),
		"an empty --sources item":       push("--sources", "tools.mod,"),
		"a --sources out of the tree":   push("--sources", "../tools.mod"),
		"an absolute --sources":         push("--sources", filepath.ToSlash(tr.top)+"/tools.mod"),
		"an unclean --sources":          push("--sources", "./tools.mod"),
		"a --tools out of the tree":     with("pre-commit", "--tools", "../.tools"),
		"--keep of a git name":          with("pre-commit", "--keep", "git_dir"),
		"--keep of a name hatch sets":   with("pre-commit", "--keep", "goenv"),
		"--keep of the full switch":     with("pre-commit", "--keep", "HATCH_HOOK_FULL"),
		"--keep of no name":             with("pre-commit", "--keep", "A=B"),
		"--keep of an empty item":       with("pre-commit", "--keep", "HOME,"),
		"--full-when of a short ref":    push("--sources", "tools.mod", "--full-when", "main"),
		"--timeout of zero":             with("pre-commit", "--timeout", "0s"),
	}
	for name, args := range cases {
		code, out := hookRun(t, tr.top, baseEnv(), "", args...)
		if code != exitUsage || !strings.Contains(out, "usage: hatch hook pre-commit") {
			t.Errorf("%s: exit %d, want %d and the usage:\n%s", name, code, exitUsage, out)
		}
	}
	if got := tr.calls(t); got != nil {
		t.Errorf("a refused call ran the task: %q", got)
	}
}

// TestThePreCommitHookRunsTheTaskAtTheTopOfTheTree: pre-commit, run from a
// folder below the top, runs the task once at the top, and answers its own
// exit code, a red one included.
func TestThePreCommitHookRunsTheTaskAtTheTopOfTheTree(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{fail: []string{"red"}, exit: 7})
	below := filepath.Join(tr.top, "hooks")
	if code, out := hookRun(t, below, baseEnv(), "", append([]string{"pre-commit", "--"}, tr.task(t, "pre-commit")...)...); code != 0 {
		t.Fatalf("pre-commit: exit %d, want 0:\n%s", code, out)
	}
	if code, out := hookRun(t, below, baseEnv(), "", append([]string{"pre-commit", "--"}, tr.task(t, "red")...)...); code != 7 || !strings.Contains(out, "red fails") {
		t.Errorf("a red task: exit %d, want its own 7 and its output:\n%s", code, out)
	}
	if got, want := tr.calls(t), []string{"pre-commit @top", "red @top"}; !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
}

// TestThePrePushHookRunsTheTaskOnceForTheCleanHead: a push of the clean HEAD
// runs the task at the top once, however many refs carry its tree, and so
// does a push git gives no line for, and a line that is not git's four fields
// with a full sha is passed over. It says what runs, and how a person skips it.
func TestThePrePushHookRunsTheTaskOnceForTheCleanHead(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	cases := []struct {
		name  string
		stdin string
	}{
		{"one ref", "refs/heads/topic " + tr.second + " refs/heads/topic " + zero + "\n"},
		{"two refs, one tree", "refs/heads/topic " + tr.second + " refs/heads/topic " + zero + "\nrefs/heads/topic " + tr.second + " refs/heads/also " + zero + "\n"},
		{"no line", ""},
		{"lines that are not ref lines", "garbage\nrefs/heads/topic " + tr.second + " refs/heads/topic\nrefs/heads/topic " + tr.second[:12] + " refs/heads/topic " + zero + "\n" +
			"refs/heads/topic " + strings.ToUpper(tr.second) + " refs/heads/topic " + zero + "\nrefs/heads/topic " + tr.second + " refs/heads/topic " + zero + "\n"},
	}
	for _, c := range cases {
		before := len(tr.calls(t))
		args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
		code, out := hookRun(t, tr.top, baseEnv(), c.stdin, args...)
		if code != 0 || !strings.Contains(out, "hatch hook pre-push: running ") || !strings.Contains(out, "(git push --no-verify skips it)") {
			t.Errorf("%s: exit %d, want 0 and the words of what runs:\n%s", c.name, code, out)
		}
		if got := tr.calls(t)[before:]; !slices.Equal(got, []string{"pre-push @top"}) {
			t.Errorf("%s: the task ran as %q, want once at the top", c.name, got)
		}
	}
}

// TestAPushThatOnlyDeletesRunsNoTask: a push whose every line deletes a ref
// passes, names the refs, and runs no task.
func TestAPushThatOnlyDeletesRunsNoTask(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	code, out := tr.prePush(t, zero, []string{"refs/heads/gone", "refs/heads/also-gone"})
	if code != 0 || !strings.Contains(out, "only deletes refs/heads/gone refs/heads/also-gone; no code to check") {
		t.Errorf("a push that only deletes: exit %d, want 0 and the refs named:\n%s", code, out)
	}
	if got := tr.calls(t); got != nil {
		t.Errorf("a push that only deletes ran the task: %q", got)
	}
}

// pushShas runs pre-push in tr for a push of each sha to a ref of its own, with --sources tools.mod and flags.
func (tr tree) pushShas(t *testing.T, shas []string, flags ...string) (int, string) {
	t.Helper()
	var stdin strings.Builder
	for i, sha := range shas {
		fmt.Fprintf(&stdin, "refs/heads/x %s refs/heads/r%d %s\n", sha, i, zero)
	}
	args := append(append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod"}, flags...), "--")
	return hookRun(t, tr.top, baseEnv(), stdin.String(), append(args, tr.task(t, "pre-push")...)...)
}

// gone fails t unless the throwaway tree the stand-in last ran in, and the
// fresh folder that held it, are removed, and the clone lists no worktree
// but its own.
func (tr tree) gone(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(tr.wdlog)
	if err != nil {
		t.Fatalf("the stand-in wrote no folder: %v", err)
	}
	if wd := string(b); filepath.Base(wd) != "tree" {
		t.Errorf("the stand-in last ran in %s, not a throwaway tree", wd)
	} else if _, err := os.Lstat(filepath.Dir(wd)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the throwaway tree's folder %s is left (%v)", filepath.Dir(wd), err)
	}
	tr.oneWorktree(t)
}

// oneWorktree fails t unless git lists the clone's own worktree alone.
func (tr tree) oneWorktree(t *testing.T) {
	t.Helper()
	if n := strings.Count(gitOut(t, tr.top, "worktree", "list", "--porcelain"), "worktree "); n != 1 {
		t.Errorf("git lists %d worktrees after the push, want the clone's alone", n)
	}
}

// TestAPushFromAnIndexThatHidesAChangeIsRefused: git status and git diff
// trust the index's assume-unchanged and skip-worktree flags, so a change
// under either is seen by neither the clean check nor the hook-source check;
// a push from such an index is refused with exit 2 and the fix, before any
// task runs, a change to a tree file and to a hook source alike.
func TestAPushFromAnIndexThatHidesAChangeIsRefused(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"a.txt", "tools.mod"} {
		for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
			t.Run(file+" "+flag, func(t *testing.T) {
				t.Parallel()
				tr := newTree(t, standinCfg{})
				put(t, tr.top, file, "three\n")
				gitT(t, tr.top, "update-index", flag, file)
				code, out := tr.pushShas(t, []string{tr.second})
				if want := "the index marks " + file + " assume-unchanged or skip-worktree"; code != exitRefused || !strings.Contains(out, want) || !strings.Contains(out, "refused") {
					t.Errorf("exit %d, want %d and %q:\n%s", code, exitRefused, want, out)
				}
				if got := tr.calls(t); got != nil {
					t.Errorf("a refused push ran the task: %q", got)
				}
			})
		}
	}
}

// TestAPushOfAnotherTreeRunsInAThrowawayTree: a pushed tree that is not the
// clean checkout's (another commit, HEAD with a change, staged or not, or
// beside an untracked file) runs the task once in a throwaway tree of that
// commit, and the clean HEAD's at the top; --isolated runs the clean HEAD's in
// one too. The task's code is the push's, a red one included, and each
// throwaway tree and its folder are removed after, pass or fail.
func TestAPushOfAnotherTreeRunsInAThrowawayTree(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		cfg   standinCfg
		plant func(t *testing.T, tr tree)
		shas  func(tr tree) []string
		flags []string
		code  int
		want  []string
	}{
		{"another commit", standinCfg{}, func(*testing.T, tree) {}, func(tr tree) []string { return []string{tr.first} }, nil, 0,
			[]string{"pre-push a.txt=one @elsewhere"}},
		{"another commit, on two refs", standinCfg{}, func(*testing.T, tree) {}, func(tr tree) []string { return []string{tr.first, tr.first} }, nil, 0,
			[]string{"pre-push a.txt=one @elsewhere"}},
		{"HEAD with a change", standinCfg{}, func(t *testing.T, tr tree) { put(t, tr.top, "a.txt", "three\n") }, func(tr tree) []string { return []string{tr.second} }, nil, 0,
			[]string{"pre-push a.txt=two @elsewhere"}},
		{"HEAD with a staged change", standinCfg{}, func(t *testing.T, tr tree) { put(t, tr.top, "a.txt", "three\n"); gitT(t, tr.top, "add", "a.txt") }, func(tr tree) []string { return []string{tr.second} }, nil, 0,
			[]string{"pre-push a.txt=two @elsewhere"}},
		{"HEAD beside an untracked file", standinCfg{}, func(t *testing.T, tr tree) { put(t, tr.top, "deep/new.txt", "new\n") }, func(tr tree) []string { return []string{tr.second} }, nil, 0,
			[]string{"pre-push a.txt=two @elsewhere"}},
		{"the clean HEAD and another commit", standinCfg{}, func(*testing.T, tree) {}, func(tr tree) []string { return []string{tr.second, tr.first} }, nil, 0,
			[]string{"pre-push a.txt=two @top", "pre-push a.txt=one @elsewhere"}},
		{"the clean HEAD, --isolated", standinCfg{}, func(*testing.T, tree) {}, func(tr tree) []string { return []string{tr.second} }, []string{"--isolated"}, 0,
			[]string{"pre-push a.txt=two @elsewhere"}},
		{"another commit, red", standinCfg{fail: []string{"pre-push"}, exit: 7}, func(*testing.T, tree) {}, func(tr tree) []string { return []string{tr.first} }, nil, 7,
			[]string{"pre-push a.txt=one @elsewhere"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg := c.cfg
			cfg.cat, cfg.wd = "a.txt", true
			tr := newTree(t, cfg)
			c.plant(t, tr)
			code, out := tr.pushShas(t, c.shas(tr), c.flags...)
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
			if !strings.Contains(out, "so the task runs on it in a throwaway tree") {
				t.Errorf("the push did not say it runs in a throwaway tree:\n%s", out)
			}
			if got := tr.calls(t); !slices.Equal(got, c.want) {
				t.Errorf("the task ran as %q, want %q", got, c.want)
			}
			tr.gone(t)
		})
	}
}

// TestIsolatedKeepsAFileGitIgnoresFromThePushTask: at the top of the tree a
// file git ignores reaches the task, and in the throwaway tree --isolated
// gives the clean HEAD it is not there.
func TestIsolatedKeepsAFileGitIgnoresFromThePushTask(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{cat: "secret.txt", wd: true})
	put(t, tr.top, ".git/info/exclude", ".tools\nsecret.txt\n")
	put(t, tr.top, "secret.txt", "planted\n")
	if code, out := tr.pushShas(t, []string{tr.second}); code != 0 {
		t.Fatalf("the clean HEAD at the top: exit %d:\n%s", code, out)
	}
	if code, out := tr.pushShas(t, []string{tr.second}, "--isolated"); code != 0 {
		t.Fatalf("the clean HEAD, --isolated: exit %d:\n%s", code, out)
	}
	if got, want := tr.calls(t), []string{"pre-push secret.txt=planted @top", "pre-push secret.txt= @elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
	tr.gone(t)
}

// TestToolsAreLinkedIntoTheThrowawayTreeAndUnlinkedFirst: --tools is linked
// at its path in the throwaway tree, so the task reads the clone's pinned
// tools there, and the link is taken away before the tree: the clone's tools
// are whole after. A --tools the clone lacks is refused, no task runs, and the
// tree is removed.
func TestToolsAreLinkedIntoTheThrowawayTreeAndUnlinkedFirst(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{cat: ".tools/bin/pin", wd: true})
	put(t, tr.top, ".tools/bin/pin", "pinned\n")
	if code, out := tr.pushShas(t, []string{tr.first}, "--tools", ".tools"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if got, want := tr.calls(t), []string{"pre-push .tools/bin/pin=pinned @elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
	tr.gone(t)
	if b, err := os.ReadFile(filepath.Join(tr.top, ".tools", "bin", "pin")); err != nil || string(b) != "pinned\n" {
		t.Errorf("the clone's tools are not whole after the tree is removed: %q, %v", b, err)
	}

	bare := newTree(t, standinCfg{})
	code, out := bare.pushShas(t, []string{bare.first}, "--tools", "missing")
	if code != exitRefused || !strings.Contains(out, "--tools missing is not in the clone") {
		t.Errorf("--tools the clone lacks: exit %d, want %d:\n%s", code, exitRefused, out)
	}
	if got := bare.calls(t); got != nil {
		t.Errorf("a refused push ran the task: %q", got)
	}
	bare.oneWorktree(t)
}

// TestPrepareRunsFirstInAThrowawayTreeAlone: --prepare runs the task with its
// last argument swapped, in the throwaway tree before the task; a failure
// there is a refusal and the task does not run. The clean HEAD at the top is
// not prepared: its tree is the person's.
func TestPrepareRunsFirstInAThrowawayTreeAlone(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{cat: "a.txt", wd: true})
	if code, out := tr.pushShas(t, []string{tr.first}, "--prepare", "prep"); code != 0 || !strings.Contains(out, "preparing it with ") {
		t.Fatalf("exit %d, want 0 and the words of what prepares:\n%s", code, out)
	}
	tr.gone(t)
	if code, out := tr.pushShas(t, []string{tr.second}, "--prepare", "prep"); code != 0 {
		t.Fatalf("the clean HEAD: exit %d:\n%s", code, out)
	}
	if got, want := tr.calls(t), []string{"prep a.txt=one @elsewhere", "pre-push a.txt=one @elsewhere", "pre-push a.txt=two @top"}; !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}

	red := newTree(t, standinCfg{fail: []string{"prep"}, wd: true})
	code, out := red.pushShas(t, []string{red.first}, "--prepare", "prep")
	if code != exitRefused || !strings.Contains(out, "--prepare prep failed") {
		t.Errorf("a failed prepare: exit %d, want %d and the reason:\n%s", code, exitRefused, out)
	}
	if got, want := red.calls(t), []string{"prep @elsewhere"}; !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q: the task after a failed prepare", got, want)
	}
	red.gone(t)
}

// TestMergesIntoRefusesACommitThatDoesNotMerge: with --merges-into, a pushed
// commit that merges into the ref runs the task, one that conflicts is
// refused with the files named, and a ref that names no commit is refused,
// never passed; a refused push runs no task.
func TestMergesIntoRefusesACommitThatDoesNotMerge(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	if code, out := tr.pushShas(t, []string{tr.second}, "--merges-into", "main"); code != 0 {
		t.Fatalf("a commit that merges: exit %d:\n%s", code, out)
	}
	if code, out := tr.pushShas(t, []string{tr.second}, "--merges-into", "refs/heads/none"); code != exitRefused || !strings.Contains(out, "--merges-into refs/heads/none names no commit here") {
		t.Errorf("a ref that names no commit: exit %d, want %d:\n%s", code, exitRefused, out)
	}
	gitT(t, tr.top, "switch", "-q", "main")
	put(t, tr.top, "a.txt", "other\n")
	gitT(t, tr.top, "commit", "-q", "-am", "other")
	gitT(t, tr.top, "switch", "-q", "topic")
	if code, out := tr.pushShas(t, []string{tr.second}, "--merges-into", "main"); code != exitRefused || !strings.Contains(out, "does not merge into main; these files conflict: a.txt") {
		t.Errorf("a commit that conflicts: exit %d, want %d and a.txt named:\n%s", code, exitRefused, out)
	}
	if got := tr.calls(t); len(got) != 1 {
		t.Errorf("the task ran as %q, want once, for the commit that merges", got)
	}
}

// TestAFileGitIgnoresReachesThePushTaskButNotWhatGoBuilds: the clean check
// reads no file git ignores, so an ignored file beside the clean HEAD passes
// and reaches the task (the gap a later --isolated closes). An ignored
// go.work or vendor folder would have go build against code the push does
// not carry, so the task gets GOWORK=off, and the caller's is dropped, unless
// go.work is tracked at the top; and -mod=readonly at the end of GOFLAGS,
// after a GOFLAGS --keep hands on, unless vendor/modules.txt is tracked.
func TestAFileGitIgnoresReachesThePushTaskButNotWhatGoBuilds(t *testing.T) {
	t.Parallel()
	commit := func(t *testing.T, tr tree, name, body string) string {
		put(t, tr.top, name, body)
		gitT(t, tr.top, "add", name)
		gitT(t, tr.top, "commit", "-q", "-m", name)
		return gitOut(t, tr.top, "rev-parse", "HEAD")
	}
	cases := []struct {
		name  string
		plant func(t *testing.T, tr tree) string
		keep  []string
		want  string
	}{
		{"an ignored go.work, vendor folder and file", func(t *testing.T, tr tree) string {
			put(t, tr.top, ".git/info/exclude", ".tools\ngo.work\nvendor/\nextra.txt\n")
			put(t, tr.top, "go.work", "go 1.21\n\nuse .\n")
			put(t, tr.top, "vendor/modules.txt", "# example.com/dep v0.0.0\n")
			put(t, tr.top, "extra.txt", "not pushed\n")
			return tr.second
		}, nil, "pre-push GOWORK=off GOFLAGS=-mod=readonly @top"},
		{"a tracked go.work", func(t *testing.T, tr tree) string {
			return commit(t, tr, "go.work", "go 1.21\n\nuse .\n")
		}, nil, "pre-push GOWORK= GOFLAGS=-mod=readonly @top"},
		{"a tracked vendor folder", func(t *testing.T, tr tree) string {
			return commit(t, tr, "vendor/modules.txt", "# example.com/dep v0.0.0\n")
		}, nil, "pre-push GOWORK=off GOFLAGS= @top"},
		{"the caller's GOFLAGS, kept", func(_ *testing.T, tr tree) string {
			return tr.second
		}, []string{"--keep", "GOFLAGS"}, "pre-push GOWORK=off GOFLAGS=-mod=mod -mod=readonly @top"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr := newTree(t, standinCfg{show: []string{"GOWORK", "GOFLAGS"}})
			sha := c.plant(t, tr)
			stdin := "refs/heads/x " + sha + " refs/heads/topic " + zero + "\n"
			args := append(append(append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod"}, c.keep...), "--"), tr.task(t, "pre-push")...)
			env := append(withoutVars(baseEnv(), []string{"GOFLAGS"}), "GOWORK=/planted/go.work", "GOFLAGS=-mod=mod")
			code, out := hookRun(t, tr.top, env, stdin, args...)
			if code != 0 {
				t.Fatalf("exit %d, want 0:\n%s", code, out)
			}
			if got := tr.calls(t); !slices.Equal(got, []string{c.want}) {
				t.Errorf("the task ran as %q, want %q", got, c.want)
			}
		})
	}
	t.Run("go builds the pushed copy, not an ignored vendored one", func(t *testing.T) {
		t.Parallel()
		tr := newTree(t, standinCfg{})
		put(t, tr.top, "dep/go.mod", "module example.com/dep\n\ngo 1.21\n")
		put(t, tr.top, "dep/dep.go", "package dep\n\nfunc Name() string { return \"pushed\" }\n")
		put(t, tr.top, "go.mod", "module example.com/m\n\ngo 1.21\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n")
		put(t, tr.top, "main.go", "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/dep\"\n)\n\nfunc main() { fmt.Println(\"dep is \" + dep.Name()) }\n")
		gitT(t, tr.top, "add", "-A")
		gitT(t, tr.top, "commit", "-q", "-m", "a module")
		sha := gitOut(t, tr.top, "rev-parse", "HEAD")
		put(t, tr.top, ".git/info/exclude", ".tools\nvendor/\n")
		put(t, tr.top, "vendor/modules.txt", "# example.com/dep v0.0.0 => ./dep\n## explicit; go 1.21\nexample.com/dep\n# example.com/dep => ./dep\n")
		put(t, tr.top, "vendor/example.com/dep/dep.go", "package dep\n\nfunc Name() string { return \"vendored\" }\n")
		goPath, err := exec.LookPath("go")
		if err != nil {
			t.Fatal(err)
		}
		stdin := "refs/heads/x " + sha + " refs/heads/topic " + zero + "\n"
		base := append(withoutVars(baseEnv(), []string{"GOFLAGS", "GOTOOLCHAIN"}), "GOTOOLCHAIN=local")
		rows := []struct {
			name string
			add  []string
			two  bool // a goflags beside a GOFLAGS, two variables only where names differ by case
		}{
			{"no GOFLAGS", nil, false},
			{"a lower-case goflags, kept", []string{"goflags=-v"}, false},
			{"a lower-case goflags beside GOFLAGS=-mod=vendor, kept", []string{"goflags=-v", "GOFLAGS=-mod=vendor"}, true},
			{"two GOFLAGS, the vendor value last, kept", []string{"GOFLAGS=-v", "GOFLAGS=-mod=vendor"}, false},
		}
		for _, r := range rows {
			if r.two && foldEnvNames {
				continue
			}
			env := append(slices.Clone(base), r.add...)
			code, out := hookRun(t, tr.top, env, stdin, "pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--keep", "GOTOOLCHAIN,GOFLAGS", "--", goPath, "run", ".")
			if code != 0 || !strings.Contains(out, "dep is pushed") {
				t.Errorf("%s: exit %d, want 0 and the pushed copy built:\n%s", r.name, code, out)
			}
		}
	})
}

// TestWithGoFlagGoesOnTheGOFLAGSGoReads: the flag goes at the end of the one
// variable go reads as GOFLAGS, by the system's rule for names, and a
// GOFLAGS=flag is added when there is none: a goflags in another case is
// GOFLAGS where names fold (Windows), and is not where they do not.
func TestWithGoFlagGoesOnTheGOFLAGSGoReads(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		env  []string
		fold bool
		want []string
	}{
		{"none", []string{"A=1"}, false, []string{"A=1", "GOFLAGS=-f"}},
		{"GOFLAGS", []string{"GOFLAGS=-v"}, false, []string{"GOFLAGS=-v -f"}},
		{"an empty GOFLAGS", []string{"GOFLAGS="}, false, []string{"GOFLAGS=-f"}},
		{"a goflags, names apart", []string{"goflags=-v"}, false, []string{"goflags=-v", "GOFLAGS=-f"}},
		{"a goflags beside GOFLAGS, names apart", []string{"goflags=-v", "GOFLAGS=-x"}, false, []string{"goflags=-v", "GOFLAGS=-x -f"}},
		{"a goflags, names folded", []string{"goflags=-v"}, true, []string{"goflags=-v -f"}},
		{"GoFlags, names folded", []string{"GoFlags=-v"}, true, []string{"GoFlags=-v -f"}},
		{"none, names folded", nil, true, []string{"GOFLAGS=-f"}},
	}
	for _, c := range cases {
		if got := withGoFlag(slices.Clone(c.env), "-f", c.fold); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	// Two entries of the name: os/exec keeps the last and getenv reads the
	// first, so one entry comes back, the last one's, and -mod=readonly ends it.
	twice := []struct {
		name string
		env  []string
		fold bool
		want []string
	}{
		{"two GOFLAGS, the vendor value first", []string{"GOFLAGS=-mod=vendor", "A=1", "GOFLAGS=-v"}, false,
			[]string{"A=1", "GOFLAGS=-v -mod=readonly"}},
		{"two GOFLAGS, the vendor value last", []string{"GOFLAGS=-v", "A=1", "GOFLAGS=-mod=vendor"}, false,
			[]string{"A=1", "GOFLAGS=-mod=vendor -mod=readonly"}},
		{"two GOFLAGS, names folded", []string{"GOFLAGS=-v", "GOFLAGS=-mod=vendor"}, true,
			[]string{"GOFLAGS=-mod=vendor -mod=readonly"}},
		{"goflags then GOFLAGS, names folded", []string{"goflags=-mod=vendor", "GOFLAGS=-v"}, true,
			[]string{"GOFLAGS=-v -mod=readonly"}},
		{"GOFLAGS then goflags, names folded", []string{"GOFLAGS=-v", "goflags=-mod=vendor"}, true,
			[]string{"goflags=-mod=vendor -mod=readonly"}},
	}
	for _, c := range twice {
		if got := withGoFlag(slices.Clone(c.env), "-mod=readonly", c.fold); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestFullWhenSaysWhetherItsRefIsPushed: with --full-when, the task gets
// HATCH_HOOK_FULL=1 when that ref is among the pushed, and 0 when it is not;
// with none, it gets no HATCH_HOOK_FULL, the caller's included.
func TestFullWhenSaysWhetherItsRefIsPushed(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{show: []string{FullVar}})
	full := []string{"--full-when", "refs/heads/main"}
	cases := []struct {
		name  string
		refs  []string
		flags []string
		want  string
	}{
		{"a branch", []string{"refs/heads/topic"}, full, "0"},
		{"main", []string{"refs/heads/main"}, full, "1"},
		{"a branch and main", []string{"refs/heads/topic", "refs/heads/main"}, full, "1"},
		{"a ref that only ends as main", []string{"refs/heads/not/refs/heads/main"}, full, "0"},
		{"no flag, the caller's dropped", []string{"refs/heads/main"}, nil, ""},
	}
	for _, c := range cases {
		before := len(tr.calls(t))
		var stdin strings.Builder
		for _, ref := range c.refs {
			stdin.WriteString("refs/heads/x " + tr.second + " " + ref + " " + zero + "\n")
		}
		args := append(append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod"}, c.flags...), "--")
		code, out := hookRun(t, tr.top, append(baseEnv(), FullVar+"=planted"), stdin.String(), append(args, tr.task(t, "pre-push")...)...)
		if code != 0 {
			t.Fatalf("%s: exit %d:\n%s", c.name, code, out)
		}
		want := "pre-push " + FullVar + "=" + c.want + " @top"
		if got := tr.calls(t)[before:]; !slices.Equal(got, []string{want}) {
			t.Errorf("%s: the task ran as %q, want %q", c.name, got, want)
		}
	}
}

// TestThePrePushHookRefusesACommitWhoseHookDiffersFromItsOwn: a pushed commit
// must carry each of --sources as the work tree holds them, and the hook file
// that runs (hooks/pre-push, under core.hooksPath) named or not; a branch whose
// source differs, pushed from another checkout, is refused and runs no task,
// and the same branch from its own checkout passes. A source the work tree
// lacks is refused before any push is read.
func TestThePrePushHookRefusesACommitWhoseHookDiffersFromItsOwn(t *testing.T) {
	t.Parallel()
	for _, src := range []string{"tools.mod", "hooks/pre-push"} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			tr := newTree(t, standinCfg{})
			gitT(t, tr.top, "switch", "-q", "-c", "other")
			put(t, tr.top, src, "another hook\n")
			gitT(t, tr.top, "commit", "-q", "-am", "another hook")
			other := gitOut(t, tr.top, "rev-parse", "HEAD")
			gitT(t, tr.top, "switch", "-q", "topic")
			code, out := tr.prePush(t, other, []string{"refs/heads/other"})
			if code != exitRefused || !strings.Contains(out, "(its hook differs)") {
				t.Fatalf("a branch whose %s differs: exit %d, want %d and the reason:\n%s", src, code, exitRefused, out)
			}
			if got := tr.calls(t); got != nil {
				t.Errorf("a refused push ran the task: %q", got)
			}
			gitT(t, tr.top, "switch", "-q", "other")
			if code, out := tr.prePush(t, other, []string{"refs/heads/other"}); code != 0 {
				t.Errorf("the same branch from its own checkout: exit %d, want 0:\n%s", code, out)
			}
		})
	}
	t.Run("hooks/pre-push, under a hooks path through a link", func(t *testing.T) {
		t.Parallel()
		tr := newTree(t, standinCfg{})
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(tr.top, link); err != nil {
			t.Fatal(err)
		}
		gitT(t, tr.top, "config", "core.hooksPath", filepath.Join(link, "hooks"))
		gitT(t, tr.top, "switch", "-q", "-c", "other")
		put(t, tr.top, "hooks/pre-push", "another hook\n")
		gitT(t, tr.top, "commit", "-q", "-am", "another hook")
		other := gitOut(t, tr.top, "rev-parse", "HEAD")
		gitT(t, tr.top, "switch", "-q", "topic")
		code, out := tr.prePush(t, other, []string{"refs/heads/other"})
		if code != exitRefused || !strings.Contains(out, "(its hook differs)") {
			t.Fatalf("a branch whose linked hook differs: exit %d, want %d and the reason:\n%s", code, exitRefused, out)
		}
	})
	t.Run("a source the work tree lacks", func(t *testing.T) {
		t.Parallel()
		tr := newTree(t, standinCfg{})
		args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod,missing.sum", "--"}, tr.task(t, "pre-push")...)
		code, out := hookRun(t, tr.top, baseEnv(), "refs/heads/x "+tr.second+" refs/heads/topic "+zero+"\n", args...)
		if code != exitRefused || !strings.Contains(out, "missing.sum is not in the work tree") {
			t.Errorf("exit %d, want %d and the source named:\n%s", code, exitRefused, out)
		}
		if got := tr.calls(t); got != nil {
			t.Errorf("a refused push ran the task: %q", got)
		}
	})
}

// installAs puts this test binary into dir as name, under the file name a
// program named so has here (proc.LocalFileName): a hard link where the disk
// makes one, else a copy.
func installAs(t *testing.T, dir, name string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, proc.LocalFileName(name))
	if os.Link(exe, p) == nil {
		return p
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestTheTasksProgramIsFoundOrRefusedByName: a task named by a path is read
// from the top of the tree, and one not there is refused with the fix; a bare
// name is found in --tools' bin folder first, which leads the task's PATH, and
// a bare name on no folder of the PATH is refused. Nothing runs on a refusal.
func TestTheTasksProgramIsFoundOrRefusedByName(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{show: []string{"PATH"}})
	bin := filepath.Join(tr.top, ".tools", "bin")
	installAs(t, bin, "hatchtask")
	code, out := hookRun(t, tr.top, baseEnv(), "", "pre-commit", "--tools", ".tools", "--", "hatchtask", "standin-task", tr.cfg, "pre-commit")
	if code != 0 {
		t.Fatalf("a bare name in --tools: exit %d, want 0:\n%s", code, out)
	}
	got := tr.calls(t)
	first := ""
	if len(got) == 1 {
		first, _, _ = strings.Cut(strings.TrimPrefix(got[0], "pre-commit PATH="), string(os.PathListSeparator))
	}
	// The top as the hook names it and as the test does may differ by a link (/var and /private/var
	// on macOS): the folder is what is held.
	a, errA := os.Stat(first)
	b, errB := os.Stat(bin)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Errorf("the task ran as %q, want once with %s first on its PATH", got, bin)
	}
	code, out = hookRun(t, tr.top, baseEnv(), "", "pre-commit", "--tools", ".tools", "--", ".tools/bin/hatchtask", "standin-task", tr.cfg, "by-path")
	if code != 0 || len(tr.calls(t)) != 2 {
		t.Errorf("a path from the top: exit %d, want 0 and a run:\n%s", code, out)
	}
	refused := map[string][]string{
		"is not there: build it":      {"pre-commit", "--", ".tools/bin/missing", "standin-task", tr.cfg, "x"},
		"is on no folder of the PATH": {"pre-commit", "--", "hatch-no-such-task", "standin-task", tr.cfg, "x"},
	}
	for say, args := range refused {
		code, out := hookRun(t, tr.top, baseEnv(), "", args...)
		if code != exitRefused || !strings.Contains(out, say) {
			t.Errorf("%q: exit %d, want %d and %q:\n%s", args[2], code, exitRefused, say, out)
		}
	}
	if n := len(tr.calls(t)); n != 2 {
		t.Errorf("a refused program ran: %d calls, want 2", n)
	}
}

// plantedLeaks are variables a caller could set for a commit or a push to
// change what a task checks: a tool's switch, git's config from the
// environment, go's flags, caches, experiments, a file of go variables, and
// cgo, some in another case than their tool's. The allowlist drops each.
func plantedLeaks() []string {
	return []string{
		"TASK_DRY=true", "task_silent=true", "GOLANGCI_DIFF_PROCESSOR_PATCH=none", "NODE_OPTIONS=--require=x",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.pager", "GIT_CONFIG_VALUE_0=planted", "GIT_CONFIG_PARAMETERS='core.pager'='planted'",
		"GIT_DIR=planted", "GIT_WORK_TREE=planted", "GIT_OBJECT_DIRECTORY=planted",
		"GOFLAGS=-planted", "GOMODCACHE=planted", "GOCACHE=planted", "gocache=planted", "GOCACHEPROG=x",
		"GOEXPERIMENT=planted", "GODEBUG=planted=1", "CGO_ENABLED=planted", "GOENV=planted", "GOTOOLCHAIN=planted",
	}
}

// TestTheHookGivesTheTaskOnlyTheAllowlist: none of plantedLeaks, in any case,
// reaches the task of either hook; what --keep names does, in the case the
// caller wrote it; and the task gets GOENV=off and GIT_OPTIONAL_LOCKS=0, and
// its PATH.
func TestTheHookGivesTheTaskOnlyTheAllowlist(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{envlog: true})
	environ := append(append(baseEnv(), plantedLeaks()...), "Hatch_Kept_Name=kept")
	for _, args := range [][]string{
		{"pre-commit", "--keep", "HATCH_KEPT_NAME", "--"},
		{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--keep", "hatch_kept_name", "--"},
	} {
		stdin := "refs/heads/x " + tr.second + " refs/heads/topic " + zero + "\n"
		code, out := hookRun(t, tr.top, environ, stdin, append(args, tr.task(t, args[0])...)...)
		if code != 0 {
			t.Fatalf("%s: exit %d:\n%s", args[0], code, out)
		}
		b, err := os.ReadFile(tr.envlog)
		if err != nil {
			t.Fatal(err)
		}
		env := strings.Split(string(b), "\n")
		for _, kv := range plantedLeaks() {
			k, _, _ := strings.Cut(kv, "=")
			// hatch's own values pass: GOENV=off, and at a push -mod=readonly
			// alone, which holds that the planted -planted was dropped.
			own := (strings.EqualFold(k, "GOENV") && valueOf(env, k) == "off") ||
				(args[0] == "pre-push" && strings.EqualFold(k, "GOFLAGS") && valueOf(env, k) == "-mod=readonly")
			if v := valueOf(env, k); v != "" && !own {
				t.Errorf("%s: %s reached the task as %q", args[0], k, v)
			}
		}
		for _, want := range []string{"Hatch_Kept_Name=kept", "GOENV=off", "GIT_OPTIONAL_LOCKS=0"} {
			if !slices.Contains(env, want) {
				t.Errorf("%s: the task has no %s", args[0], want)
			}
		}
		if valueOf(env, "PATH") == "" {
			t.Errorf("%s: the task has no PATH", args[0])
		}
	}
}

// TestThePreCommitHookGivesTaskTheIndexGitNames: git commit -a or with paths
// names a temporary index in GIT_INDEX_FILE, relative to the top, and
// pre-commit's task gets it made absolute; pre-push's task never gets one, nor
// do hatch's own git reads, which then find the clean checkout clean.
func TestThePreCommitHookGivesTaskTheIndexGitNames(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{show: []string{"GIT_INDEX_FILE"}})
	code, out := hookRun(t, tr.top, append(baseEnv(), "GIT_INDEX_FILE=.git/next-index-1.lock"), "", append([]string{"pre-commit", "--"}, tr.task(t, "pre-commit")...)...)
	if code != 0 {
		t.Fatalf("pre-commit: exit %d:\n%s", code, out)
	}
	callers := "GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "callers-index")
	args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
	code, out = hookRun(t, tr.top, append(baseEnv(), callers), "refs/heads/x "+tr.second+" refs/heads/topic "+zero+"\n", args...)
	if code != 0 {
		t.Fatalf("pre-push with a caller's index: exit %d, want 0 (the caller's index reached a git):\n%s", code, out)
	}
	want := []string{"pre-commit GIT_INDEX_FILE=" + filepath.Join(tr.top, ".git", "next-index-1.lock") + " @top", "pre-push GIT_INDEX_FILE= @top"}
	got := tr.calls(t)
	if len(got) == 2 {
		// The top as the test spells it and as the hook makes it absolute may differ by a link
		// (/var and /private/var on macOS): the name below it is what is held.
		if p, ok := strings.CutPrefix(got[0], "pre-commit GIT_INDEX_FILE="); ok {
			got[0] = "pre-commit GIT_INDEX_FILE=" + sameTop(t, tr.top, strings.TrimSuffix(p, " @top")) + " @top"
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
}

// sameTop is p with its folder as top spells it, when that folder is the same as top's.
func sameTop(t *testing.T, top, p string) string {
	t.Helper()
	dir := filepath.Dir(filepath.Dir(p))
	a, errA := os.Stat(dir)
	b, errB := os.Stat(top)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		return filepath.Join(top, filepath.Base(filepath.Dir(p)), filepath.Base(p))
	}
	return p
}

// goRun runs go with args and env through proc.Run, and is its stdout.
func goRun(t *testing.T, env []string, args ...string) string {
	t.Helper()
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not on PATH")
	}
	res, err := proc.Run(t.Context(), proc.Cmd{Path: goPath, Args: args, Env: env, Dir: proc.NeutralDir(), Timeout: time.Minute, MaxOutput: 1 << 20, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 {
		t.Fatalf("go %v: %v, exit %d\n%s", args, err, res.Code, res.Stderr)
	}
	return strings.TrimSpace(string(res.Stdout))
}

// TestTheHookReadsGoPrivateFromThePersonsOwnFileAlone: GOPRIVATE, GONOPROXY
// and GONOSUMDB reach the task as go reads them from the person's own go env
// -w file at its default place under the home; a GOENV the caller sets names
// no file they are read from, and the task's go has GOENV off.
func TestTheHookReadsGoPrivateFromThePersonsOwnFileAlone(t *testing.T) {
	t.Parallel()
	home := proc.HomeEnv(t.TempDir())
	var names []string
	for _, kv := range home {
		k, v, _ := strings.Cut(kv, "=")
		names = append(names, k)
		if err := os.MkdirAll(v, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := append(withoutVars(baseEnv(), append(append(names, "GOENV", "GOFLAGS"), goPrivateNames()...)), home...)
	goenv := goRun(t, env, "env", "GOENV")
	if err := os.MkdirAll(filepath.Dir(goenv), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goenv, []byte("GOPRIVATE=person.example/*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	callers := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(callers, []byte("GONOSUMDB=planted.example/*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := newTree(t, standinCfg{show: append(goPrivateNames(), "GOENV")})
	code, out := hookRun(t, tr.top, append(env, "GOENV="+callers), "", append([]string{"pre-commit", "--"}, tr.task(t, "pre-commit")...)...)
	if code != 0 {
		t.Fatalf("pre-commit: exit %d:\n%s", code, out)
	}
	want := []string{"pre-commit GOPRIVATE=person.example/* GONOPROXY=person.example/* GONOSUMDB=person.example/* GOENV=off @top"}
	if got := tr.calls(t); !slices.Equal(got, want) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
}

// countWriter counts what is written, and keeps none of it.
type countWriter struct{ n int }

func (w *countWriter) Write(p []byte) (int, error) { w.n += len(p); return len(p), nil }

// TestATaskThatDoesNotRunToItsEndIsRefusedAndSaysSo: a task that reaches
// --timeout, or writes past the output cap, is ended, tree and all, and the
// hook exits 2 and says it did not run to its end; a task that a kill ends
// fails the hook and logs nothing. On Unix that kill is a signal, which the
// hook names; on Windows it is TerminateProcess with code 1, which is the
// task's code. taskEnd's own row holds the words of each end.
func TestATaskThatDoesNotRunToItsEndIsRefusedAndSaysSo(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{hang: []string{"hang"}, kill: []string{"kill"}, big: []string{"big"}})
	code, out := hookRun(t, tr.top, baseEnv(), "", append([]string{"pre-commit", "--timeout", "3s", "--"}, tr.task(t, "hang")...)...)
	if code != exitRefused || !strings.Contains(out, "did not run to its end") || !strings.Contains(out, "timeout") {
		t.Errorf("a task past its timeout: exit %d, want %d and its end named:\n%s", code, exitRefused, out)
	}
	var big countWriter
	var errs bytes.Buffer
	code = Run(t.Context(), tr.top, baseEnv(), append([]string{"pre-commit", "--"}, tr.task(t, "big")...), strings.NewReader(""), &big, &errs)
	if code != exitRefused || !strings.Contains(errs.String(), "did not run to its end") || !strings.Contains(errs.String(), "output cap") || big.n > maxOutput {
		t.Errorf("a task past the output cap: exit %d, %d bytes relayed, want %d and its end named:\n%s", code, big.n, exitRefused, errs.String())
	}
	code, out = hookRun(t, tr.top, baseEnv(), "", append([]string{"pre-commit", "--"}, tr.task(t, "kill")...)...)
	if code == 0 || (code == exitRefused) != strings.Contains(out, "was ended by a signal") {
		t.Errorf("a task a kill ended: exit %d, want a failure, and words of a signal with exit 2 alone:\n%s", code, out)
	}
	if got := tr.calls(t); got != nil {
		t.Errorf("a task that did not run to its end logged %q", got)
	}
}

// TestTaskEndNamesEachEnd holds the code and words of each way a task ends.
func TestTaskEndNamesEachEnd(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		res  proc.Result
		err  error
		code int
		say  string
	}{
		{"green", proc.Result{End: proc.EndExited, Code: 0}, nil, 0, ""},
		{"its own red", proc.Result{End: proc.EndExited, Code: 1}, nil, 1, ""},
		{"its own code", proc.Result{End: proc.EndExited, Code: 7}, nil, 7, ""},
		{"a signal", proc.Result{End: proc.EndSignal, Code: -1}, nil, exitRefused, "was ended by a signal"},
		{"no code", proc.Result{Code: -1}, nil, exitRefused, "was ended by a signal"},
		{"an NTSTATUS", proc.Result{End: proc.EndAbnormal, Code: 5, Status: 0xC0000005}, nil, exitRefused, "ended abnormally (status 0xc0000005)"},
		{"its timeout", proc.Result{}, proc.Ended{Why: proc.WhyDeadline}, exitRefused, "did not run to its end: proc: the run reached its timeout"},
		{"the cap", proc.Result{}, proc.Ended{Why: proc.WhyCap}, exitRefused, "did not run to its end: proc: the program wrote more than the output cap"},
		{"a refusal", proc.Result{}, proc.ErrRefused, exitRefused, "did not run to its end"},
	}
	for _, c := range cases {
		code, why := taskEnd(c.res, c.err)
		if code != c.code || !strings.HasPrefix(why, c.say) || (c.say == "") != (why == "") {
			t.Errorf("%s: %d %q, want %d %q", c.name, code, why, c.code, c.say)
		}
	}
}

// FuzzParseGoPrivate holds parseGoPrivate over any bytes: it never panics, an
// error answers no variable, each answered is a set name of goPrivateNames,
// once and in order, and it answers the same twice.
func FuzzParseGoPrivate(f *testing.F) {
	for _, seed := range []string{
		`{"GOPRIVATE":"example.com/*","GONOPROXY":"","GONOSUMDB":"example.com/*"}`,
		`{}`, `null`, `[]`, `{"GOPRIVATE": 5}`, `{"goprivate":"x"}`, `{"GOPRIVATE":"a=b"}`, "{",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		set, err := parseGoPrivate(data)
		if err != nil && set != nil {
			t.Fatalf("parseGoPrivate(%q) = %q with error %v: an error answers no variables", data, set, err)
		}
		names, next := goPrivateNames(), 0
		for _, kv := range set {
			k, v, _ := strings.Cut(kv, "=")
			j := slices.Index(names[next:], k)
			if j < 0 || v == "" {
				t.Fatalf("parseGoPrivate(%q) = %q: %q is not a set name, once and in order", data, set, kv)
			}
			next += j + 1
		}
		if again, err2 := parseGoPrivate(data); !slices.Equal(again, set) || (err2 == nil) != (err == nil) {
			t.Fatalf("parseGoPrivate(%q) answered %q, %v and then %q, %v", data, set, err, again, err2)
		}
	})
}

// put writes body to name, with / between its parts, under dir, making its folders.
func put(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// gitArgs are the settings every test git call gets: an author, no signing, no
// background work, and no hook of the test repository's own.
func gitArgs(args []string) []string {
	return append([]string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)
}

// gitOut runs git in dir through gitrun, with no hook, and is its stdout, trimmed.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(testgit.Out(t, dir, gitArgs(args)...))
}

// gitT runs git in dir as gitOut does, and drops what it prints.
func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitOut(t, dir, args...)
}

var _ io.Writer = (*countWriter)(nil)

// hexName is a remote ref name as HATCH_HOOK_REFS carries it: the lower-case hex of its bytes.
func hexName(name string) string { return hex.EncodeToString([]byte(name)) }

// TestThePushedRefsReachTheTask: the task of a push gets HATCH_HOOK_REFS, the <local sha>:<remote sha>:<hex of the remote ref name> triples of the
// refs pushed at the tree it runs on, joined by commas in the order git gave them, a deletion left out and the
// caller's own value dropped; with no pair for the tree there is none to give, and --keep cannot name it.
//
// What it costs when this fails: hatch leak reads a range the push is not, or a planted variable stands for it.
func TestThePushedRefsReachTheTask(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{show: []string{RefsVar}})
	other := strings.Repeat("a", 40)
	var stdin strings.Builder
	stdin.WriteString("refs/heads/x " + tr.second + " refs/heads/x " + zero + "\n")
	stdin.WriteString("refs/heads/y " + tr.second + " refs/heads/y " + other + "\n")
	stdin.WriteString("(delete) " + zero + " refs/heads/gone " + other + "\n")
	before := len(tr.calls(t))
	args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
	code, out := hookRun(t, tr.top, append(baseEnv(), RefsVar+"=planted"), stdin.String(), args...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	want := "pre-push " + RefsVar + "=" + tr.second + ":" + zero + ":" + hexName("refs/heads/x") + "," + tr.second + ":" + other + ":" + hexName("refs/heads/y") + " @top"
	if got := tr.calls(t)[before:]; !slices.Equal(got, []string{want}) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
	code, out = hookRun(t, tr.top, baseEnv(), "", "pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--keep", RefsVar, "--", "x")
	if code != 2 {
		t.Errorf("--keep of the refs variable: exit %d, want 2:\n%s", code, out)
	}
}

// TestAnAnnotatedTagPushReachesTheTaskAsTheObjectPushed: git hands a pushed
// annotated tag to the hook as the tag object, and the task is given the
// object pushed, so leak can read the tag's own text, and the hook reads the commit it names for its checks.
//
// What it costs when this fails: the task reads a tag object's sha as a
// commit, and no release can be tagged.
func TestAnAnnotatedTagPushReachesTheTaskAsTheObjectPushed(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{show: []string{RefsVar}})
	gitT(t, tr.top, "tag", "-a", "-m", "release", "v1.0.0", tr.second)
	obj := gitOut(t, tr.top, "rev-parse", "refs/tags/v1.0.0")
	if obj == tr.second {
		t.Fatal("the tag is not an annotated object")
	}
	stdin := "refs/tags/v1.0.0 " + obj + " refs/tags/v1.0.0 " + zero + "\n"
	before := len(tr.calls(t))
	args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
	code, out := hookRun(t, tr.top, baseEnv(), stdin, args...)
	want := "pre-push " + RefsVar + "=" + obj + ":" + zero + ":" + hexName("refs/tags/v1.0.0") + " @top"
	if got := tr.calls(t)[before:]; code != 0 || !slices.Equal(got, []string{want}) {
		t.Errorf("exit %d, the task ran as %q, want %q:\n%s", code, got, want, out)
	}
}

// TestATagOfNoCommitIsRefusedAndRunsNoTask: a pushed tag of a tree names no
// commit, so the hook refuses it and runs no task.
//
// What it costs when this fails: an object that is no commit is passed on as
// a pushed range.
func TestATagOfNoCommitIsRefusedAndRunsNoTask(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{})
	gitT(t, tr.top, "tag", "-a", "-m", "tree", "tree-tag", tr.second+"^{tree}")
	obj := gitOut(t, tr.top, "rev-parse", "refs/tags/tree-tag")
	stdin := "refs/tags/tree-tag " + obj + " refs/tags/tree-tag " + zero + "\n"
	before := len(tr.calls(t))
	args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
	code, out := hookRun(t, tr.top, baseEnv(), stdin, args...)
	if got := tr.calls(t)[before:]; code == 0 || len(got) != 0 {
		t.Errorf("exit %d, the task ran as %q, want a refusal and no run:\n%s", code, got, out)
	}
}

// TestARefNameWithACommaStaysOneEntry: the remote ref name a push publishes reaches the task as hex, so a comma or
// any byte in it cannot join or split the entries, and the name is the remote's, never the local ref's.
//
// What it costs when this fails: a branch named a,b is read as two refs, or its name is read as another's.
func TestARefNameWithACommaStaysOneEntry(t *testing.T) {
	t.Parallel()
	tr := newTree(t, standinCfg{show: []string{RefsVar}})
	before := len(tr.calls(t))
	args := append([]string{"pre-push", "--remote=origin", "--url=u", "--sources", "tools.mod", "--"}, tr.task(t, "pre-push")...)
	code, out := hookRun(t, tr.top, baseEnv(), "refs/heads/local-only "+tr.second+" refs/heads/a,b "+zero+"\n", args...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	want := "pre-push " + RefsVar + "=" + tr.second + ":" + zero + ":" + hexName("refs/heads/a,b") + " @top"
	if got := tr.calls(t)[before:]; !slices.Equal(got, []string{want}) {
		t.Errorf("the task ran as %q, want %q", got, want)
	}
}
