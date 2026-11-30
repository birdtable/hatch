package runs

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// procSrc is a package a that starts a program through go-proc's proc.Cmd, the body being the lines of its run.
func procSrc(decls, body string) string {
	return "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\n" + decls + "\nfunc run() {\n" + body + "\n}\n"
}

// A proc.Cmd literal's Path, a constant of the module, is the program it holds; a literal by address, and the
// import under another name, count as well.
//
// What it costs when this fails: a program started through go-proc is not counted, and a repo that moves its
// starts to go-proc leaves the one-adapter rule seeing none of them.
func TestAProcCmdLiteralPathIsAStartSite(t *testing.T) {
	t.Parallel()
	const gitPath = "const gitPath = \"/usr/bin/git\"\n"
	cases := map[string]string{
		"literal":    procSrc(gitPath, "\t_ = proc.Cmd{Path: gitPath}"),
		"by address": procSrc(gitPath, "\t_ = &proc.Cmd{Path: gitPath, Args: []string{\"git\"}}"),
		"a string":   procSrc("", "\t_ = proc.Cmd{Path: \"/usr/bin/git\"}"),
		"renamed":    "package a\n\nimport p \"github.com/birdtable/go-proc/proc\"\n\n" + gitPath + "\nfunc run() { _ = p.Cmd{Path: gitPath} }\n",
	}
	for name, src := range cases {
		runs, unchecked, err := Runs(tree(map[string]string{"a/a.go": src}), testModule)
		if err != nil || len(unchecked) != 0 {
			t.Fatalf("%s: %v %v", name, err, unchecked)
		}
		if want := map[string][]string{"a": {"git"}}; !maps.EqualFunc(runs, want, slices.Equal) {
			t.Errorf("%s: runs %v, want %v", name, runs, want)
		}
	}
}

// An assignment to the Path of a local proc.Cmd, declared by var or from a literal, is a start site too.
//
// What it costs when this fails: a Cmd built field by field starts its program unseen.
func TestAnAssignedProcCmdPathIsAStartSite(t *testing.T) {
	t.Parallel()
	const gitPath = "const gitPath = \"/usr/bin/git\"\n"
	cases := map[string]string{
		"var":     procSrc(gitPath, "\tvar c proc.Cmd\n\tc.Path = gitPath\n\t_ = c"),
		"pointer": procSrc(gitPath, "\tvar c *proc.Cmd = &proc.Cmd{}\n\tc.Path = gitPath\n\t_ = c"),
		"literal": procSrc(gitPath, "\tc := proc.Cmd{Args: []string{\"git\"}}\n\tc.Path = gitPath\n\t_ = c"),
	}
	for name, src := range cases {
		runs, unchecked, err := Runs(tree(map[string]string{"a/a.go": src}), testModule)
		if err != nil || len(unchecked) != 0 {
			t.Fatalf("%s: %v %v", name, err, unchecked)
		}
		if want := map[string][]string{"a": {"git"}}; !maps.EqualFunc(runs, want, slices.Equal) {
			t.Errorf("%s: runs %v, want %v", name, runs, want)
		}
	}
}

// A Path the check cannot resolve is an unseen site with its file and line.
//
// What it costs when this fails: a program chosen where the check cannot see passes, started through go-proc.
func TestAProcCmdPathItCannotFollowIsAFinding(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"literal":   "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nfunc run(p string) {\n\t_ = proc.Cmd{Path: p}\n}\n",
		"assigned":  "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nfunc run(p string) {\n\tvar c proc.Cmd\n\tc.Path = p\n\t_ = c\n}\n",
		"a literal": "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nfunc run(p string) {\n\tc := &proc.Cmd{}\n\tc.Path = p\n\t_ = c\n}\n",
	}
	line := map[string]int{"literal": 6, "assigned": 7, "a literal": 7}
	for name, src := range cases {
		runs, unchecked, err := Runs(tree(map[string]string{"a/a.go": src}), testModule)
		if err != nil || len(runs) != 0 {
			t.Fatalf("%s: %v %v", name, err, runs)
		}
		if len(unchecked) != 1 || unchecked[0].File != "a/a.go" || unchecked[0].Line != line[name] || !strings.Contains(unchecked[0].What, "unchecked variable") {
			t.Errorf("%s: %v, want one at a/a.go:%d", name, unchecked, line[name])
		}
	}
}

// Only go-proc's proc.Cmd is a start site, and only a local variable's Path: a Cmd of another package, or of
// a package variable, names no program.
//
// What it costs when this fails: any struct called Cmd with a Path is taken for a program, and the check
// refuses code that runs nothing.
func TestOnlyGoProcsCmdNamesAProgram(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"another package": "package a\n\nimport \"example.com/other/proc\"\n\nfunc run(p string) { _ = proc.Cmd{Path: p} }\n",
		"own type":        "package a\n\ntype Cmd struct{ Path string }\n\nfunc run(p string) { _ = Cmd{Path: p} }\n",
		"package var":     "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nvar c proc.Cmd\n\nfunc run(p string) {\n\tc.Path = p\n}\n",
	}
	for name, src := range cases {
		runs, unchecked, err := Runs(tree(map[string]string{"a/a.go": src}), testModule)
		if err != nil || len(runs) != 0 || len(unchecked) != 0 {
			t.Errorf("%s: %v %v %v", name, err, runs, unchecked)
		}
	}
}

// hatch runs list prints a go-proc start site with the others, and the judgement holds it to the rules.
//
// What it costs when this fails: the command, not the library, leaves go-proc starts out of its list and
// its verdict.
func TestListAndJudgeSeeAProcCmdSite(t *testing.T) {
	t.Parallel()
	dir := module(t, map[string]string{
		"a/a.go": procSrc("const gitPath = \"/usr/bin/git\"\n", "\t_ = proc.Cmd{Path: gitPath}"),
		"b/b.go": "package b\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nfunc Run(p string) {\n\t_ = proc.Cmd{Path: p}\n}\n",
	})
	code, out := runRuns(t, "list", "--root", dir)
	if code != 0 || !strings.Contains(out, "a git") || !strings.Contains(out, "unseen b/b.go:6") {
		t.Fatalf("list: exit %d: %s", code, out)
	}
	code, out = runRuns(t, "--root", dir, "--rules", rulesFile(t, "git a\n"))
	if code != 1 || !strings.Contains(out, "b/b.go:6: a program chosen where the check cannot see it, in package b") {
		t.Fatalf("judge: exit %d: %s", code, out)
	}
	code, out = runRuns(t, "--root", dir, "--rules", rulesFile(t, "git a\nunseen b\n"))
	if code != 0 {
		t.Fatalf("on the row: exit %d: %s", code, out)
	}
}

// A proc.Detached has a Path that starts a program as a proc.Cmd's does, through proc.Start: its literal, an
// assignment to a local one's Path, and a Path it cannot follow are read the same way.
//
// What it costs when this fails: the starts that outlive their session, which go-proc starts through
// Detached, are the ones a repo that moves to go-proc loses from the check.
func TestAProcDetachedPathIsAStartSite(t *testing.T) {
	t.Parallel()
	const gitPath = "const gitPath = \"/usr/bin/git\"\n"
	seen := map[string]string{
		"literal":  procSrc(gitPath, "\t_, _ = proc.Start(proc.Detached{Path: gitPath})"),
		"var":      procSrc(gitPath, "\tvar d proc.Detached\n\td.Path = gitPath\n\t_, _ = proc.Start(d)"),
		"assigned": procSrc(gitPath, "\td := &proc.Detached{}\n\td.Path = gitPath\n\t_ = d"),
	}
	for name, src := range seen {
		runs, unchecked, err := Runs(tree(map[string]string{"a/a.go": src}), testModule)
		if err != nil || len(unchecked) != 0 {
			t.Fatalf("%s: %v %v", name, err, unchecked)
		}
		if want := map[string][]string{"a": {"git"}}; !maps.EqualFunc(runs, want, slices.Equal) {
			t.Errorf("%s: runs %v, want %v", name, runs, want)
		}
	}
	unseen := map[string]string{
		"literal":  "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nfunc run(p string) {\n\t_, _ = proc.Start(proc.Detached{Path: p})\n}\n",
		"assigned": "package a\n\nimport \"github.com/birdtable/go-proc/proc\"\n\nfunc run(p string) {\n\tvar d proc.Detached\n\td.Path = p\n\t_, _ = proc.Start(d)\n}\n",
	}
	line := map[string]int{"literal": 6, "assigned": 7}
	for name, src := range unseen {
		runs, unchecked, err := Runs(tree(map[string]string{"a/a.go": src}), testModule)
		if err != nil || len(runs) != 0 {
			t.Fatalf("%s: %v %v", name, err, runs)
		}
		if len(unchecked) != 1 || unchecked[0].File != "a/a.go" || unchecked[0].Line != line[name] {
			t.Errorf("%s: %v, want one at a/a.go:%d", name, unchecked, line[name])
		}
	}
}
