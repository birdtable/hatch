package size

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	p, err := gitrun.Find()
	if err != nil {
		t.Skip("git is not on PATH")
	}
	g := gitrun.Git{Path: p, Timeout: time.Minute, MaxOutput: 1 << 20}
	res, err := g.Run(context.Background(), dir, args...)
	if err != nil || res.Code != 0 {
		t.Fatalf("git %s failed: %v\n%s", args[0], err, res.Stderr)
	}
}

// plant writes files (slash path -> content) into a fresh git work tree, adds the first part of them (those whose
// path is in tracked) and leaves the rest untracked.
func plant(t *testing.T, files map[string]string, tracked ...string) string {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir)
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range tracked {
		gitT(t, dir, "add", "--", n)
	}
	return dir
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

const ten = "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"

// A total one over the ceiling is red and names both numbers, and at the ceiling it is green.
//
// What it costs when this fails: a library grows past its ceiling unseen, or a push is refused at it.
func TestATotalOverTheCeilingByOneIsRedAndAtItIsGreen(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{"a.go": ten}, "a.go")
	if code, out, errb := run(t, "--dir", dir, "--ceiling", "10"); code != 0 || out != "10\n" {
		t.Errorf("at the ceiling: exit %d, out %q, want 0 and 10\n%s", code, out, errb)
	}
	code, out, errb := run(t, "--dir", dir, "--ceiling", "9")
	if code != 1 || out != "10\n" || !strings.Contains(errb, "10 lines is over the ceiling of 9") {
		t.Errorf("over by one: exit %d, out %q, err %q, want 1, 10 and the numbers named", code, out, errb)
	}
}

// An untracked file counts, an ignored one does not, a test file does not, and each exclude leaves out its
// folder and what is under it.
//
// What it costs when this fails: the count is not the code a push holds.
func TestWhichFilesCount(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"tracked.go":       ten,
		"untracked.go":     ten,
		"ignored.go":       ten,
		".gitignore":       "ignored.go\n",
		"x_test.go":        ten,
		"sub/y_test.go":    ten,
		"tools/t.go":       ten,
		"ui/testdata/p.go": ten,
		"ui/keep.go":       ten,
		"notgo.txt":        ten,
		"deleted.go":       ten,
	}, "tracked.go", ".gitignore", "x_test.go", "tools/t.go", "ui/testdata/p.go", "ui/keep.go", "deleted.go")
	if err := os.Remove(filepath.Join(dir, "deleted.go")); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"all":   "50\n", // tracked, untracked, tools, testdata, keep
		"tools": "40\n",
		"both":  "30\n",
	}
	_, out, _ := run(t, "--dir", dir, "--ceiling", "1000")
	if out != want["all"] {
		t.Errorf("no exclude: %q, want %q", out, want["all"])
	}
	_, out, _ = run(t, "--dir", dir, "--ceiling", "1000", "--exclude", "tools")
	if out != want["tools"] {
		t.Errorf("exclude tools: %q, want %q", out, want["tools"])
	}
	_, out, _ = run(t, "--dir", dir, "--ceiling", "1000", "--exclude", "tools", "--exclude", "ui/testdata")
	if out != want["both"] {
		t.Errorf("two excludes: %q, want %q", out, want["both"])
	}
}

// A folder that is no git work tree is red, with exit 1.
//
// What it costs when this fails: a run outside a work tree is green on a count of nothing.
func TestAFolderThatIsNoWorkTreeIsRed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(ten), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := run(t, "--dir", dir, "--ceiling", "1000")
	if code != 1 || out != "" || !strings.Contains(errb, "git cannot list the files") {
		t.Errorf("no work tree: exit %d, out %q, err %q, want 1 and git's refusal", code, out, errb)
	}
}

// A ceiling that is no number, a negative one, none at all, an extra word, a bad exclude and an empty --dir are
// each exit 2 with the usage, and nothing is counted.
//
// What it costs when this fails: a mistyped Taskfile row is green.
func TestAWrongFlagIsAUsageError(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--ceiling", "many"},
		{"--ceiling", "-1"},
		{},
		{"--ceiling", "5", "extra"},
		{"--ceiling", "5", "--exclude", ":(top)x"},
		{"--ceiling", "5", "--exclude", ""},
		{"--ceiling", "5", "--dir", ""},
	} {
		code, out, errb := run(t, args...)
		if code != 2 || out != "" || !strings.Contains(errb, "usage: hatch size") {
			t.Errorf("hatch size %q: exit %d, out %q, want 2 and the usage", args, code, out)
		}
	}
}

// --by-module prints a line for each go.mod, a file counted in the nearest one above it, then the total.
//
// What it costs when this fails: a multi-module repository's lines are charged to the wrong module.
func TestByModuleCountsEachFileInItsNearestModule(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"go.mod":        "module a\n",
		"a.go":          ten,
		"sub/go.mod":    "module a/sub\n",
		"sub/s.go":      "1\n2\n",
		"sub/deep/d.go": "1\n",
		"plain/p.go":    "1\n2\n3\n",
		"empty/go.mod":  "module a/empty\n",
	})
	code, out, errb := run(t, "--dir", dir, "--ceiling", "100", "--by-module")
	want := "module .: 13\nmodule empty: 0\nmodule sub: 3\n16\n"
	if code != 0 || out != want {
		t.Errorf("by module: exit %d, out %q, want %q\n%s", code, out, want, errb)
	}
}
