package fall

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/testgit"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	ident := []string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}
	testgit.Out(t, dir, append(ident, args...)...)
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "planted")
}

func check(t *testing.T, q Request) Result {
	t.Helper()
	got, err := Check(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const pin = "module tools\n\ngo 1.27\n\nrequire github.com/birdtable/hatch "

// The first list is taken whole, and from the commit that holds it on, it only falls.
func TestCheckHoldsTheListToTheMergeBase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put(t, dir, "a.go", "package a // the file a list names, long enough for git to follow it when it moves\n")
	put(t, dir, "tools/hatch.mod", pin+"v0.3.0\n")
	commit(t, dir)
	git(t, dir, "switch", "-q", "-c", "work")

	a := Key{"a.go", "x"}
	q := Request{Dir: dir, File: "list.tsv", Base: "main", Found: map[Key]int{a: 2}, Write: "there at the start"}
	got := check(t, q)
	said(t, got.Problems)
	if !got.Spared[a] || len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "taken whole") {
		t.Fatalf("the first list: %+v", got)
	}
	commit(t, dir)
	git(t, dir, "switch", "-q", "main")
	git(t, dir, "merge", "-q", "--ff-only", "work")
	git(t, dir, "switch", "-q", "work")

	q.Write = ""
	said(t, check(t, q).Problems)
	put(t, dir, "list.tsv", "a.go\tx\t3\twhy\n")
	q.Found = map[Key]int{a: 3}
	said(t, check(t, q).Problems, "1 more than the merge base")

	// A renamed list is held to what it held under its old name.
	git(t, dir, "mv", "list.tsv", "other.tsv")
	renamed := q
	renamed.File = "other.tsv"
	said(t, check(t, renamed).Problems, "1 more than the merge base")
	git(t, dir, "mv", "other.tsv", "list.tsv")

	// A move takes the line along.
	git(t, dir, "mv", "a.go", "b.go")
	put(t, dir, "list.tsv", "b.go\tx\t2\twhy\n")
	q.Found = map[Key]int{{"b.go", "x"}: 2}
	said(t, check(t, q).Problems)

	// A new id is let in by the move of the pin that brings it, and by nothing else.
	put(t, dir, "list.tsv", "b.go\tx\t2\twhy\nb.go\ty\t1\twhy\n")
	q.Found = map[Key]int{{"b.go", "x"}: 2, {"b.go", "y"}: 1}
	q.Since = func(id string) string { return map[string]string{"y": "v0.4.0"}[id] }
	said(t, check(t, q).Problems, "b.go y")
	q.Doors = []Door{func(id string) (string, bool) { return "the half's own", id == "y" }}
	said(t, check(t, q).Problems)
	q.Doors = nil
	put(t, dir, "tools/hatch.mod", pin+"v0.4.0\n")
	said(t, check(t, q).Problems)

	// A line for a file that is gone is red, though the run was not asked to read it.
	q.Judged = func(string) bool { return false }
	put(t, dir, "list.tsv", "a.go\tx\t2\twhy\n")
	said(t, check(t, q).Problems, "a.go x: it has a line and nothing for it to hold")

	// A rewrite says which new file it left with no line.
	put(t, dir, "c.go", "package c\n")
	git(t, dir, "add", "c.go")
	q.Judged, q.Write, q.Found = nil, "why", map[Key]int{{"c.go", "x"}: 1}
	if notes := check(t, q).Notes; !slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, "c.go is new") }) {
		t.Errorf("a rewrite with a new file: notes %q, want one for c.go", notes)
	}
}

// A list git cannot read at the merge base is not one that was not there: a new line stays refused.
func TestCheckIsRedWhereGitCannotReadTheMergeBase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put(t, dir, "list.tsv", "a.go\tx\t1\twhy\n")
	commit(t, dir)
	blob := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "main:list.tsv"))
	if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "list.tsv", "a.go\tx\t1\twhy\nb.go\tx\t1\twhy\n")
	found := map[Key]int{{"a.go", "x"}: 1, {"b.go", "x"}: 1}
	got, err := Check(t.Context(), Request{Dir: dir, File: "list.tsv", Base: "main", Found: found})
	if err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("%+v, %v: want an error", got, err)
	}
}

func TestCheckRefusesAListItCannotHold(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put(t, dir, "a.go", "package a\n")
	put(t, dir, "list.tsv", "a.go\tx\t1\twhy\n")
	commit(t, dir)
	for _, c := range []struct{ name, file, base, want string }{
		{"no list", "none.tsv", "main", "is not there"},
		{"no such base", "list.tsv", "nowhere", "no merge base"},
		{"a file that is no list", "a.go", "main", "of the list"},
		{"a path that is not clean", "x/../list.tsv", "main", "not a clean path"},
		{"a path with a backslash", `x\list.tsv`, "main", "not a clean path"},
	} {
		_, err := Check(t.Context(), Request{Dir: dir, File: c.file, Base: c.base})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := Check(t.Context(), Request{Dir: dir}); err != nil {
		t.Errorf("with no list named: %v", err)
	}
}

// Each way At cannot answer is an error, and only a path the commit does not hold is not there.
func TestAtRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put(t, dir, "sub/a.go", "package a\n")
	commit(t, dir)
	r, err := open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ rev, rel, want string }{
		{"HEAD", `sub\a.go`, "not a clean path"},
		{"HEAD", "x/../sub/a.go", "not a clean path"},
		{"HEAD", "../a.go", "not a clean path"},
		{"HEAD", ".", "not a clean path"},
		{"nowhere", "sub/a.go", "cannot be looked for"},
		{"HEAD", "sub", "cannot be read"},
		{"HEAD", "Sub/A.go", "as git spells it"},
	} {
		_, there, err := At(t.Context(), r.git, r.root, c.rev, c.rel)
		if there || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s at %s: there %v, %v, want %q", c.rel, c.rev, there, err, c.want)
		}
	}
	if _, there, err := At(t.Context(), r.git, r.root, "HEAD", "sub/none"); there || err != nil {
		t.Errorf("a path the commit does not hold: there %v, %v", there, err)
	}
}
