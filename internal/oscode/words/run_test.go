package words

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/oscode"
	"github.com/birdtable/hatch/internal/testgit"
)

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
	ident := []string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}
	testgit.Out(t, dir, "add", "-A")
	testgit.Out(t, dir, append(ident, "commit", "-q", "-m", "c")...)
}

// ran runs the half in dir and wants the exit code and each text in what it printed.
func ran(t *testing.T, dir string, code int, args []string, want ...string) string {
	t.Helper()
	var out, errs strings.Builder
	got := Half().Run(t.Context(), append([]string{"--dir", dir, "--base", "main"}, args...), &out, &errs)
	said := out.String() + errs.String()
	if got != code {
		t.Fatalf("%v: exit %d, want %d:\n%s", args, got, code, said)
	}
	for _, w := range want {
		if !strings.Contains(said, w) {
			t.Fatalf("%v: want %q in:\n%s", args, w, said)
		}
	}
	return said
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put(t, dir, "p/a.go", "package p\n\nvar A = \"/tmp/x\"\n")
	commit(t, dir)
	return dir
}

func TestAHitIsRedUntilTheListHoldsItAndTheListOnlyFalls(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	ran(t, dir, oscode.Red, nil, "p/a.go:3: kind D, path-tmp", "1 hits with no line")

	list := []string{"--list", "list.tsv"}
	ran(t, dir, oscode.Green, append([]string{"--write", "there at the start"}, list...), "taken whole")
	commit(t, dir)
	ran(t, dir, oscode.Green, list)

	put(t, dir, "p/a.go", "package p\n\nvar A = \"/tmp/x\"\nvar B = \"/tmp/y\"\n")
	ran(t, dir, oscode.Red, list, "2 hits")
	ran(t, dir, oscode.Red, append([]string{"--write", "more"}, list...), "2 hits")
}

func TestAProjectsNewRowMayBeListedAndAnOldOneMayNot(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	const row = "ours-launchctl | F | launchctl | first | - | a program of one system | a library that starts services\n"
	put(t, dir, "words.txt", "# ours\n")
	put(t, dir, "p/b.go", "package p\n\nvar B = \"launchctl\"\n")
	put(t, dir, "list.tsv", "p/a.go\tpath-tmp\t1\tthere at the start\n")
	commit(t, dir)
	args := []string{"--words", "words.txt", "--list", "list.tsv"}
	ran(t, dir, oscode.Green, args)

	put(t, dir, "words.txt", row)
	ran(t, dir, oscode.Red, args, "ours-launchctl")
	ran(t, dir, oscode.Green, append([]string{"--write", "more"}, args...))
	commit(t, dir)

	// The row is old now and takes no higher count, under its words file's old name too.
	put(t, dir, "p/b.go", "package p\n\nvar B = \"launchctl\"\nvar C = \"launchctl\"\n")
	put(t, dir, "list.tsv", "p/a.go\tpath-tmp\t1\tthere at the start\np/b.go\tours-launchctl\t2\tmore\n")
	ran(t, dir, oscode.Red, args, "1 more than the merge base")
	testgit.Out(t, dir, "mv", "words.txt", "rows.txt")
	ran(t, dir, oscode.Red, []string{"--words", "rows.txt", "--list", "list.tsv"}, "1 more than the merge base")
}

// A list or words file that git cannot pair with its old name is not taken for new.
func TestAListOrWordsFileThatLostItsNameIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "list.tsv", "p/a.go\tpath-tmp\t1\tthere at the start\n")
	put(t, dir, "words.txt", "ours-x | F | x-one | first | - | why | instead\n")
	commit(t, dir)
	testgit.Out(t, dir, "rm", "-q", "list.tsv", "words.txt")
	put(t, dir, "new.tsv", "p/a.go\tpath-tmp\t1\tanother reason altogether\n")
	put(t, dir, "new.txt", "ours-y | F | y-two | first | - | other | words\n")
	testgit.Out(t, dir, "add", "new.tsv", "new.txt")
	ran(t, dir, oscode.Red, []string{"--list", "new.tsv"}, "list.tsv, which this change removes or moves, reads as a list")
	ran(t, dir, oscode.Red, []string{"--list", "new.tsv", "--words", "new.txt"}, "words.txt, which this change removes or moves, reads as a words file")
}

// Git pairs the old file with the name it was moved to, and the one written beside it is still no
// first list.
func TestAListOrWordsFileMovedAsideIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "list.tsv", "p/a.go\tpath-tmp\t1\tthere at the start\n")
	put(t, dir, "words.txt", "ours-x | F | x-one | first | - | why | instead\n")
	commit(t, dir)
	testgit.Out(t, dir, "mv", "list.tsv", "kept.tsv")
	testgit.Out(t, dir, "mv", "words.txt", "kept.txt")
	put(t, dir, "new.tsv", "p/a.go\tpath-tmp\t1\tanother reason altogether\n")
	put(t, dir, "new.txt", "ours-y | F | y-two | first | - | other | words\n")
	testgit.Out(t, dir, "add", "new.tsv", "new.txt")
	ran(t, dir, oscode.Red, []string{"--list", "new.tsv"}, "list.tsv, which this change removes or moves, reads as a list")
	ran(t, dir, oscode.Red, []string{"--list", "new.tsv", "--words", "new.txt"}, "words.txt, which this change removes or moves, reads as a words file")
}

func TestANewWordsFileSaysItsRowsAreNew(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "words.txt", "ours-x | F | x-one | first | - | why | instead\n")
	ran(t, dir, oscode.Green, []string{"--words", "words.txt", "--list", "list.tsv", "--write", "at the start"}, "words.txt is not at the merge base, so its rows are taken as new")
}

func TestAChangedFileGitDoesNotKnowIsNamed(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "q/new.go", "package q\n")
	ran(t, dir, oscode.Green, []string{"q/new.go", "q/none.go"}, "q/new.go: git neither tracks it", "q/none.go: git neither tracks it")
	testgit.Out(t, dir, "rm", "-q", "p/a.go")
	said := ran(t, dir, oscode.Green, []string{"p/a.go"})
	if strings.Contains(said, "git neither tracks it") {
		t.Errorf("a deleted file is named:\n%s", said)
	}
}

// A words file git cannot read at the merge base opens the list for no row.
func TestAWordsFileGitCannotReadOpensNothing(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "words.txt", "ours-x | F | x | first | - | why | instead\n")
	put(t, dir, "list.tsv", "p/a.go\tpath-tmp\t1\twhy\n")
	commit(t, dir)
	blob := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "main:words.txt"))
	if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	ran(t, dir, oscode.Usage, []string{"--words", "words.txt", "--list", "list.tsv"}, "the words file", "cannot be read")
}

func TestAChangedFileIsReadWithItsPackage(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "p/b.go", "package p\n\nvar B = 1\n")
	put(t, dir, "q/c.go", "package q\n\nvar C = 1\n")
	commit(t, dir)
	ran(t, dir, oscode.Red, []string{"p/b.go"}, "p/a.go:3")
	ran(t, dir, oscode.Green, []string{"q/c.go"})
}

func TestAFileThatDoesNotParseIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "q/bad.go", "package q\n\nfunc {\n")
	commit(t, dir)
	ran(t, dir, oscode.Red, []string{"q/bad.go"}, "q/bad.go does not parse")
}

func TestADeclaredToolPassesAndADeadLineDoesNot(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	put(t, dir, "p/a.go", "package p\n") // the fixture's own hit is not this test's
	put(t, dir, "x.sh", "cygpath -u a\n")
	put(t, dir, "w.txt", "tool | cygpath | the Windows script calls it\n")
	commit(t, dir)
	out := ran(t, dir, 0, []string{"--words", "w.txt"})
	if strings.Contains(out, "script-tool") {
		t.Error(out)
	}
	put(t, dir, "w.txt", "tool | cygpath | used\ntool | echo | listed\ntool | go | pinned\ntool | nothing | dead\n")
	ran(t, dir, 1, []string{"--words", "w.txt"}, "tool echo is on every one", "tool go is Go's", "tool nothing: no script")
}
