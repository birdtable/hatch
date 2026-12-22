package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// hooksRepo makes a repository whose first commit B holds the hooks files named in base (and a README), and
// whose main moves on to M, which holds main's contents of them; refs/remotes/origin/main is M. It returns the
// folder and B, with the work tree on a branch from B.
func hooksRepo(t *testing.T, base, main map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put := func(files map[string]string) {
		for name, text := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		git(t, dir, "add", "-A")
	}
	put(map[string]string{"README": "hello\n"})
	put(base)
	git(t, dir, "commit", "-q", "-m", "base")
	b := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "branch", "feat")
	put(main)
	git(t, dir, "commit", "-q", "-m", "main moves")
	git(t, dir, "update-ref", "refs/remotes/origin/main", git(t, dir, "rev-parse", "HEAD"))
	git(t, dir, "checkout", "-q", "feat")
	return dir, b
}

// commit writes files on the branch and commits them.
func commit(t *testing.T, dir string, files map[string]string, message string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", message)
}

func merged(t *testing.T, base, main map[string]string) (string, string) {
	t.Helper()
	dir, b := hooksRepo(t, base, main)
	git(t, dir, "merge", "-q", "--no-edit", "main")
	return dir, b
}

// run leaks the branch's head over b, with the names list absent so the run ends at the names step, which the hooks
// step is read before.
func run(t *testing.T, dir, b string, env ...string) (int, string, string) {
	t.Helper()
	return leak(t, dir, append([]string{RefsVar + "=" + git(t, dir, "rev-parse", "HEAD") + ":" + b}, env...)...)
}

const (
	v1 = "#!/bin/sh\necho one\n"
	v2 = "#!/bin/sh\necho two\n"
	v3 = "#!/bin/sh\necho three\n"
)

// A branch that merges main's new hook pushes with no variable set, and the line names the file it left out.
//
// What it costs when this fails: every branch that merges main after a hooks change needs a lead's authorization
// for a file that main already armed.
func TestAHooksFileEqualToTheBaseRefsIsLeftOutAndNamed(t *testing.T) {
	t.Parallel()
	dir, b := merged(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"hooks/pre-push": v2})
	code, out, errb := run(t, dir, b)
	if !strings.Contains(out, "hooks ok, nothing under hooks/ differs from the base ref; left out as equal to origin/main: hooks/pre-push") || strings.Contains(out, "hooks refused") {
		t.Errorf("left out? exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A hooks file that differs from the base ref's is refused and named, and the variable allows it, as before.
//
// What it costs when this fails: a changed hook leaves with the push of a merge of main.
func TestAHooksFileThatDiffersFromTheBaseRefIsRefused(t *testing.T) {
	t.Parallel()
	dir, b := merged(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"hooks/pre-push": v2})
	commit(t, dir, map[string]string{"hooks/pre-push": v3}, "change the hook")
	code, out, errb := run(t, dir, b)
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") || !strings.Contains(out, "hooks refused") {
		t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
	}
	_, out, errb = run(t, dir, b, AllowHooksVar+"=1")
	if !strings.Contains(out, "hooks ok, "+AllowHooksVar+"=1 allowed hooks/pre-push") {
		t.Errorf("allowed?\nout %s\nerr %s", out, errb)
	}
}

// The same content with another mode, a new path, a deletion, a copy under a new name, and a file made a folder
// are each a difference.
//
// What it costs when this fails: a hook made executable, added, removed or renamed leaves unseen.
func TestAnEntryThatIsNotMainsIsADifference(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, dir string){
		"mode": func(t *testing.T, dir string) {
			git(t, dir, "update-index", "--chmod=+x", "hooks/pre-push")
			git(t, dir, "commit", "-q", "-m", "mode")
		},
		"new path": func(t *testing.T, dir string) { commit(t, dir, map[string]string{"hooks/extra": v2}, "new") },
		"copy under a new name": func(t *testing.T, dir string) {
			commit(t, dir, map[string]string{"hooks/other": v2}, "copy")
		},
		"deletion": func(t *testing.T, dir string) {
			git(t, dir, "rm", "-q", "hooks/pre-push")
			git(t, dir, "commit", "-q", "-m", "delete")
		},
		"a folder in its place": func(t *testing.T, dir string) {
			git(t, dir, "rm", "-q", "hooks/pre-push")
			commit(t, dir, map[string]string{"hooks/pre-push/inner": v2}, "folder")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			dir, b := merged(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"hooks/pre-push": v2})
			change(t, dir)
			code, out, errb := run(t, dir, b)
			if code != 1 || !strings.Contains(out, "hooks refused") || !strings.Contains(errb, "hooks/") {
				t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
			}
		})
	}
}

// A branch that deletes a hook main still holds, without merging main, is refused.
//
// What it costs when this fails: a push removes a hook the armed hooks keep.
func TestADeletionOfAHookMainHoldsIsRefused(t *testing.T) {
	t.Parallel()
	dir, b := hooksRepo(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"hooks/pre-push": v2})
	git(t, dir, "rm", "-q", "hooks/pre-push")
	git(t, dir, "commit", "-q", "-m", "delete")
	code, out, errb := run(t, dir, b)
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") {
		t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// With one file equal and one differing, the refusal names only the differing one, and the variable's allowance
// names only it too.
//
// What it costs when this fails: a lead's authorization covers a file the push does not change, or hides the one it does.
func TestARefusalNamesOnlyTheFilesThatDiffer(t *testing.T) {
	t.Parallel()
	two := func(a, c string) map[string]string {
		return map[string]string{"hooks/pre-push": a, "hooks/commit-msg": c}
	}
	dir, b := merged(t, two(v1, v1), two(v2, v2))
	commit(t, dir, map[string]string{"hooks/commit-msg": v3}, "change one")
	code, out, errb := run(t, dir, b)
	if code != 1 || !strings.Contains(errb, "hooks/commit-msg") || !strings.Contains(errb, "left out as equal to origin/main: hooks/pre-push") || strings.Contains(errb, "changes hooks/commit-msg, hooks/pre-push") {
		t.Errorf("named? exit %d\nout %s\nerr %s", code, out, errb)
	}
	_, out, errb = run(t, dir, b, AllowHooksVar+"=1")
	if !strings.Contains(out, AllowHooksVar+"=1 allowed hooks/commit-msg; left out as equal to origin/main: hooks/pre-push") {
		t.Errorf("allowed?\nout %s\nerr %s", out, errb)
	}
}

// A push of two spans is judged at every span's head: a file that differs there is refused whichever span lists it first.
//
// What it costs when this fails: a path equal on one span's head hides the same path changed on another's.
func TestEveryPushedSpanIsJudgedAtItsOwnHead(t *testing.T) {
	t.Parallel()
	dir, b := merged(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"hooks/pre-push": v2})
	commit(t, dir, map[string]string{"hooks/pre-push": v3}, "change the hook")
	head := git(t, dir, "rev-parse", "HEAD")
	code, out, errb := leak(t, dir, RefsVar+"="+head+":"+b+","+head+":"+git(t, dir, "rev-parse", "HEAD~1"))
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") {
		t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
	}
	code, out, errb = leak(t, dir, RefsVar+"="+head+":"+git(t, dir, "rev-parse", "HEAD~1")+","+head+":"+b)
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") {
		t.Errorf("refused in the other order? exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A hooks file whose name holds glob characters or a space is read by its own name: a sibling the pattern would
// match does not make it two entries.
//
// What it costs when this fails: such a name is exit 2 for every branch, or reads another file's entry.
func TestAHooksFileIsReadByItsOwnName(t *testing.T) {
	t.Parallel()
	base := map[string]string{"hooks/a[x]b c": v1, "hooks/axb c": v1}
	dir, b := merged(t, base, map[string]string{"hooks/a[x]b c": v2, "hooks/axb c": v1})
	code, out, errb := run(t, dir, b)
	if !strings.Contains(out, "left out as equal to origin/main: hooks/a[x]b c") {
		t.Errorf("left out? exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A base ref that is no commit is exit 2 when a hooks file is in the range, whatever the variable says, and is not
// read when none is.
//
// What it costs when this fails: a clone that never fetched passes or is refused for a reason a variable clears.
func TestAMissingBaseRefIsExit2OnlyWhenAHooksFileIsListed(t *testing.T) {
	t.Parallel()
	dir, b := merged(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"hooks/pre-push": v2})
	git(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
	for _, env := range [][]string{nil, {AllowHooksVar + "=1"}} {
		code, out, errb := run(t, dir, b, env...)
		if code != 2 || !strings.Contains(errb, "refs/remotes/origin/main is no commit") || strings.Contains(out, "hooks ok") {
			t.Errorf("exit 2? %d\nout %s\nerr %s", code, out, errb)
		}
	}
	dir2, b2 := hooksRepo(t, map[string]string{"docs": "one\n"}, map[string]string{"docs": "two\n"})
	commit(t, dir2, map[string]string{"notes.txt": "fine\n"}, "no hook")
	git(t, dir2, "update-ref", "-d", "refs/remotes/origin/main")
	_, out, errb := run(t, dir2, b2)
	if !strings.Contains(out, "hooks ok\n") {
		t.Errorf("read without need?\nout %s\nerr %s", out, errb)
	}
}
