package names

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// --list is read only from an absolute, clean path: a relative one, read
// against wherever the caller's shell stands, and one with a . or .. in it are
// each a usage error, and the refusal never names the path.
//
// What it costs when this fails: a list named relative to the folder a hook
// runs in is read from inside the tree it guards, or from whatever folder the
// caller stood in, and a path spelled with .. reaches past where it seems to.
func TestTheListIsReadOnlyFromAnAbsoluteCleanPath(t *testing.T) {
	list := listFile(t, wordOne)
	dir := repo(t)
	folder := filepath.Dir(list)
	sep := string(filepath.Separator)
	for name, p := range map[string]string{
		"a relative path":     "list",
		"a path holding a .":  folder + sep + "." + sep + "list",
		"a path holding a ..": folder + sep + ".." + sep + filepath.Base(folder) + sep + "list",
		"a doubled separator": folder + sep + sep + "list",
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(folder)
			code, out := runNames(t, "clean text\n", "--list", p, "--dir", dir, "--stdin")
			if code != 2 || !strings.Contains(out, "--list must be an absolute, clean path") || strings.Contains(out, filepath.Base(folder)) {
				t.Errorf("exit %d, want 2 with the rule and no part of the path:\n%s", code, out)
			}
		})
	}
	if code, out := runNames(t, "clean text\n", "--list", list, "--dir", dir, "--stdin"); code != 0 {
		t.Errorf("an absolute, clean path: exit %d, want 0:\n%s", code, out)
	}
}

// A list inside the work tree scanned is refused on every run, the flag given
// or not, and by the folder it lies in, not its spelling: on a
// case-insensitive disk (macOS and Windows by default) the tree spelled in
// another case is the same tree. A list outside the tree passes.
//
// What it costs when this fails: a list a commit can write, so a pull request
// that empties it passes its own scan, or one spelled in lower case slips past
// the check on the disks most developers use.
func TestAListInsideTheTreeIsRefusedInAnyCase(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "Tree")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	gittest.Init(t, dir, "-b", "main")
	write(t, dir, "a.txt", "clean\n")
	gitT(t, dir, "add", "a.txt")
	gitT(t, dir, "commit", "-q", "-m", "first")
	ls, _ := HashLines(wordOne, false)
	write(t, dir, "list", strings.Join(ls, "\n")+"\n")
	inside := filepath.Join(dir, "list")
	refused := func(name string, args ...string) {
		t.Helper()
		code, out := runNames(t, "", args...)
		if code != 2 || !strings.Contains(out, "the list lies inside the work tree") {
			t.Errorf("%s: exit %d, want 2 and the list inside the tree:\n%s", name, code, out)
		}
	}
	refused("a list in the tree, no flag", "--list", inside, "--dir", dir, "--branch")
	refused("a list in the tree, --outside-tree", "--list", inside, "--outside-tree", "--dir", dir, "--tree")
	refused("a list in the tree, --base", "--list", inside, "--dir", dir, "--base", "HEAD")

	lower := filepath.Join(parent, "tree", "list")
	a, errA := os.Stat(inside)
	b, errB := os.Stat(lower)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		refused("the tree in lower case, no flag", "--list", lower, "--dir", dir, "--branch")
		refused("the tree in lower case, --outside-tree", "--list", lower, "--outside-tree", "--dir", dir, "--branch")
	} else {
		t.Log("this disk is case-sensitive: the tree in lower case is no folder, and is not judged here")
	}

	// A link outside the tree to a folder inside it: the list is reached by a
	// path no folder of which, as spelled, is the tree's top.
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, sub, "list", strings.Join(ls, "\n")+"\n")
	link := filepath.Join(t.TempDir(), "l")
	if err := os.Symlink(sub, link); err != nil {
		t.Logf("no link can be made here (%v): the row through a link is not judged", err)
	} else {
		refused("through a link to a folder in the tree, no flag", "--list", filepath.Join(link, "list"), "--dir", dir, "--tree")
		refused("through a link to a folder in the tree, --outside-tree", "--list", filepath.Join(link, "list"), "--outside-tree", "--dir", dir, "--tree")
	}

	outside := listFile(t, wordOne)
	for _, args := range [][]string{{"--list", outside}, {"--list", outside, "--outside-tree"}} {
		if code, out := runNames(t, "", append(args, "--dir", dir, "--branch")...); code != 0 {
			t.Errorf("%v: a list outside the tree: exit %d, want 0:\n%s", args[1:], code, out)
		}
	}
}

// --branch on a HEAD on no branch, as a pull request's checkout is, reads no
// branch name and the run carries on: clean is 0, and a name in the tree
// beside it is still found.
//
// What it costs when this fails: every scan of a pull request's checkout
// exits 2, so a caller drops --branch, or the scan, from its pipeline.
func TestADetachedHeadReadsNoBranchAndCarriesOn(t *testing.T) {
	list := listFile(t, wordOne)
	dir := repo(t)
	gitT(t, dir, "checkout", "-q", "--detach")
	if code, out := runNames(t, "", "--list", list, "--dir", dir, "--branch"); code != 0 {
		t.Errorf("a detached HEAD, --branch: exit %d, want 0:\n%s", code, out)
	}
	write(t, dir, "b.txt", "see "+wordOne+"\n")
	commitAll(t, dir, "a name")
	gitT(t, dir, "checkout", "-q", "--detach")
	if code, out := runNames(t, "", "--list", list, "--dir", dir, "--branch", "--tree"); code != 1 || !strings.Contains(out, "b.txt:1: <name>") {
		t.Errorf("a detached HEAD, --branch --tree with a name in b.txt: exit %d, want 1 and its line:\n%s", code, out)
	}
}

// A tracked file deleted from disk and not from git is left out of the files
// read, as a scan of the tree on disk leaves it, and the run carries on. Its
// path is still judged, since git still lists it.
//
// What it costs when this fails: a file deleted in the work tree, as a
// checkout with a sparse or partial tree leaves many, stops every scan with
// exit 2.
func TestATrackedFileGoneFromDiskIsLeftOut(t *testing.T) {
	list := listFile(t, wordOne)
	dir := repo(t)
	write(t, dir, "notes.md", "see "+wordOne+"\n")
	write(t, dir, wordOne+".md", "clean\n")
	commitAll(t, dir, "two files")
	for _, f := range []string{"notes.md", wordOne + ".md"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	code, out := runNames(t, "", "--list", list, "--dir", dir, "--tree")
	if code != 1 || !strings.Contains(out, "<name>.md: <name> in its path") || strings.Contains(out, "notes.md") || strings.Contains(out, "gone from disk") {
		t.Errorf("two files gone, one with a name in its path: exit %d, want 1 on the path alone:\n%s", code, out)
	}
	gitT(t, dir, "rm", "-q", "--cached", wordOne+".md")
	gitT(t, dir, "commit", "-q", "-m", "untrack the path")
	code, out = runNames(t, "", "--list", list, "--dir", dir, "--tree")
	if code != 0 || !strings.Contains(out, "hatch names: 1 files, 0 commits read: no name found") {
		t.Errorf("notes.md gone with a name in its body: exit %d, want 0 on the one file on disk:\n%s", code, out)
	}
}

// A clean run prints one line on stdout: the files and the commits it read,
// and that no name was found.
//
// What it costs when this fails: a clean run prints nothing, so a log cannot
// tell a scan that read the tree and the history from one that read nothing.
func TestACleanRunPrintsItsCounts(t *testing.T) {
	list := listFile(t, wordOne)
	dir := repo(t)
	write(t, dir, "b.txt", "two\n")
	commitAll(t, dir, "second")
	write(t, dir, "c.txt", "three\n")
	commitAll(t, dir, "third")
	for _, r := range []struct {
		name string
		args []string
		want string
	}{
		{"the tree and two commits", []string{"--tree", "--base", "HEAD~2"}, "hatch names: 3 files, 2 commits read: no name found"},
		{"the tree", []string{"--tree"}, "hatch names: 3 files, 0 commits read: no name found"},
		{"the branch", []string{"--branch"}, "hatch names: 0 files, 0 commits read: no name found"},
	} {
		code, out := runNames(t, "", append([]string{"--list", list, "--dir", dir}, r.args...)...)
		if code != 0 || !strings.Contains(out, r.want+"\n") {
			t.Errorf("%s: exit %d, want 0 and %q:\n%s", r.name, code, r.want, out)
		}
	}
	if code, out := runNames(t, "clean title\n", "--list", list, "--dir", dir, "--stdin"); code != 0 || !strings.Contains(out, "hatch names: 0 files, 0 commits read: no name found") {
		t.Errorf("stdin alone: exit %d:\n%s", code, out)
	}
	write(t, dir, "d.txt", "see "+wordOne+"\n")
	commitAll(t, dir, "a name")
	if code, out := runNames(t, "", "--list", list, "--dir", dir, "--tree"); code != 1 || strings.Contains(out, "no name found") {
		t.Errorf("a finding: exit %d, want 1 and no clean line:\n%s", code, out)
	}
}

// A gap, pinned as it is, not a rule: a list outside the tree, reached
// through a link outside the tree to a link inside it that leads back out, is
// read today. The link in the tree is one a commit can change, so it should
// be refused, and is not yet: go-files' confine.Resolve hands out only the
// folder it ends in, not the folders it passes. The follow-up asks go-files
// for every folder it passes and holds each to the tree's top; it turns these
// two rows to exit 2 and renames this test. Spelled through the tree itself,
// the same link is refused already, and that row is held here too.
//
// What it costs while this holds: a commit that rewrites the link in the tree
// picks which file is read as the list, so an empty one passes every scan of
// a caller that names the list by such a path.
func TestALinkInTheTreeReachedFromOutsideIsNotYetRefused(t *testing.T) {
	dir := repo(t)
	ls, _ := HashLines(wordOne, false)
	out := t.TempDir()
	write(t, out, "list", strings.Join(ls, "\n")+"\n")
	sub := filepath.Join(dir, "sub2")
	if err := os.Mkdir(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	links := [][2]string{
		{filepath.Join(sub, "back"), out},
		{filepath.Join(outside, "l2"), sub},
		{filepath.Join(outside, "l3"), filepath.Join(sub, "back")},
	}
	for _, l := range links {
		if err := os.Symlink(l[1], l[0]); err != nil {
			t.Skipf("no link can be made here (%v): the gap is not pinned", err)
		}
	}
	code, out2 := runNames(t, "", "--list", filepath.Join(sub, "back", "list"), "--dir", dir, "--tree")
	if code != 2 || !strings.Contains(out2, "the list lies inside the work tree") {
		t.Errorf("the link in the tree spelled through the tree: exit %d, want 2 and the list inside the tree:\n%s", code, out2)
	}
	for name, p := range map[string]string{
		"through a link to the folder in the tree": filepath.Join(outside, "l2", "back", "list"),
		"through a link to the link in the tree":   filepath.Join(outside, "l3", "list"),
	} {
		code, out2 := runNames(t, "", "--list", p, "--dir", dir, "--tree")
		if code != 0 || !strings.Contains(out2, "no name found") {
			t.Errorf("%s: exit %d, want 0 as today, read past the gap:\n%s", name, code, out2)
		}
	}
}
