package leak

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gittest"
)

// The word and the home path the tests plant, written in parts so this file holds neither.
const (
	planted     = "zork" + "mid"
	plantedHome = "see /Users/" + "zorkmid" + "/notes\n"
)

// apply writes files into dir, a nil text removing the file, and commits them.
func apply(t *testing.T, dir, message string, files map[string]*string) string {
	t.Helper()
	for name, body := range files {
		if body == nil {
			git(t, dir, "rm", "-q", name)
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(*body), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
	}
	git(t, dir, "commit", "-q", "--allow-empty", "-m", message)
	return git(t, dir, "rev-parse", "HEAD")
}

// based is a repository on a branch topic, over a base commit that holds base and is origin/main.
func based(t *testing.T, base map[string]*string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	files := map[string]*string{"README": holds("hello\n")}
	for k, v := range base {
		files[k] = v
	}
	sha := apply(t, dir, "base", files)
	git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
	git(t, dir, "switch", "-q", "-c", "topic")
	return dir, sha
}

// pushed runs the check over a push of dir's HEAD onto remote, "" for a ref the remote does not hold.
func pushed(t *testing.T, dir, remote string) (int, string, string) {
	t.Helper()
	if remote == "" {
		remote = strings.Repeat("0", 40)
	}
	return leak(t, dir, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+remote, "NAMES_FILE="+namesFile(t))
}

// refused wants step's refusal to name the commit by its full id and hold each of wants, and to print no planted text.
func refused(t *testing.T, step, commit string, code int, out, errb string, wants ...string) {
	t.Helper()
	if code != 1 || !strings.Contains(out, step+" refused") {
		t.Fatalf("want %s refused: exit %d\nout %s\nerr %s", step, code, out, errb)
	}
	for _, want := range append(wants, "commit "+commit+", ", "has to be rewritten") {
		if !strings.Contains(errb, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, errb)
		}
	}
	if strings.Contains(strings.ToLower(out+errb), planted) {
		t.Errorf("the refusal printed the text it found:\n%s%s", out, errb)
	}
}

// addedThenRemoved commits first, then second, and pushes both, to a new ref and to one the remote holds: each is
// refused by step, naming the first commit.
func addedThenRemoved(t *testing.T, step string, first, second map[string]*string, wants ...string) {
	t.Helper()
	for _, existing := range []bool{false, true} {
		dir, _ := based(t, nil)
		remote := ""
		if existing {
			remote = apply(t, dir, "earlier", map[string]*string{"earlier.txt": holds("fine\n")})
		}
		bad := apply(t, dir, "add", first)
		apply(t, dir, "remove", second)
		code, out, errb := pushed(t, dir, remote)
		refused(t, step, bad, code, out, errb, wants...)
	}
}

// A listed name one commit of a push adds and a later one removes is refused: the push publishes both commits.
//
// What it costs when this fails: a private name is readable in a public repository's history.
func TestANameAddedAndRemovedInOnePushIsRefused(t *testing.T) {
	addedThenRemoved(t, "names",
		map[string]*string{"a.txt": holds("fine\nsay " + planted + "\n")},
		map[string]*string{"a.txt": holds("fine\n")},
		"a.txt, line 2: a name on the private list")
}

// The same for a home path, at the public-text step.
//
// What it costs when this fails: a home folder's owner is readable in the history.
func TestAHomePathAddedAndRemovedInOnePushIsRefused(t *testing.T) {
	addedThenRemoved(t, "public-text",
		map[string]*string{"a.txt": holds(plantedHome)},
		map[string]*string{"a.txt": holds("fine\n")},
		"a.txt, line 1: a home folder path")
}

// A file one commit adds and a later one deletes is read.
//
// What it costs when this fails: a deleted notes file stays readable in the history.
func TestAFileAddedAndDeletedInOnePushIsRead(t *testing.T) {
	addedThenRemoved(t, "names",
		map[string]*string{"gone.txt": holds(planted + "\n")},
		map[string]*string{"gone.txt": nil},
		"gone.txt, line 1: a name on the private list")
}

// A path that is itself a hit, gone by the pushed head, is read and given by its number.
//
// What it costs when this fails: a file's name stays in the history.
func TestAPathNameRemovedInOnePushIsRead(t *testing.T) {
	addedThenRemoved(t, "names",
		map[string]*string{planted + ".txt": holds("fine\n")},
		map[string]*string{planted + ".txt": nil},
		"the path of file 1")
}

// A binary file one commit adds and a later one deletes is read.
//
// What it costs when this fails: a binary that holds a name stays in the history.
func TestABinaryFileAddedAndDeletedInOnePushIsRead(t *testing.T) {
	addedThenRemoved(t, "names",
		map[string]*string{"blob.bin": holds("\x00\x01" + planted + "\x00")},
		map[string]*string{"blob.bin": nil},
		"blob.bin")
}

// A line written only in a merge's conflict resolution, and removed by a later commit, is read.
//
// What it costs when this fails: a name typed while resolving a conflict is published unread.
func TestANameInAMergeResolutionThatIsRemovedIsRead(t *testing.T) {
	dir, _ := based(t, map[string]*string{"f.txt": holds("one\n")})
	remote := apply(t, dir, "ours", map[string]*string{"f.txt": holds("ours\n")})
	git(t, dir, "switch", "-q", "-c", "side", "main")
	apply(t, dir, "theirs", map[string]*string{"f.txt": holds("theirs\n")})
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-ff", "-s", "ours", "--no-commit", "side")
	merged := apply(t, dir, "merge", map[string]*string{"f.txt": holds("both " + planted + "\n")})
	apply(t, dir, "remove", map[string]*string{"f.txt": holds("both\n")})
	code, out, errb := pushed(t, dir, remote)
	refused(t, "names", merged, code, out, errb, "f.txt, line 1: a name on the private list")
}

// A name in a commit message alone is refused. This was so before the range was read commit by commit.
//
// What it costs when this fails: a message publishes a name.
func TestANameInACommitMessageAloneIsRefused(t *testing.T) {
	dir, _ := based(t, nil)
	bad := apply(t, dir, "about "+planted, nil)
	apply(t, dir, "more", map[string]*string{"a.txt": holds("fine\n")})
	code, out, errb := pushed(t, dir, "")
	refused(t, "names", bad, code, out, errb, "message line 1")
}

// An exempted file is left out only at a commit where it has the exempted blob: an earlier version is read.
//
// What it costs when this fails: an exemption for one version of a file passes every version before it.
func TestAnEarlierVersionOfAnExemptedFileIsRead(t *testing.T) {
	exempted := "the exempted text\n"
	scratch := t.TempDir()
	gittest.Init(t, scratch, "-b", "main")
	apply(t, scratch, "x", map[string]*string{"doc.txt": &exempted})
	blob := git(t, scratch, "rev-parse", "HEAD:doc.txt")
	dir, _ := based(t, map[string]*string{exemptFile: holds(blob + " doc.txt\n")})
	bad := apply(t, dir, "draft", map[string]*string{"doc.txt": holds(planted + "\n")})
	apply(t, dir, "final", map[string]*string{"doc.txt": &exempted})
	code, out, errb := pushed(t, dir, "")
	refused(t, "names", bad, code, out, errb, "doc.txt, line 1")
}

// A commit only a second remote holds is not public, so it is read.
//
// What it costs when this fails: a commit fetched from a private fork is pushed unread.
func TestACommitOnASecondRemoteIsStillRead(t *testing.T) {
	dir, _ := based(t, nil)
	bad := apply(t, dir, "add", map[string]*string{"a.txt": holds(planted + "\n")})
	git(t, dir, "update-ref", "refs/remotes/private/fix", bad)
	apply(t, dir, "remove", map[string]*string{"a.txt": nil})
	code, out, errb := pushed(t, dir, "")
	refused(t, "names", bad, code, out, errb, "a.txt, line 1")
}

// A root commit of an unrelated history merged into the branch is read over the empty tree.
//
// What it costs when this fails: a grafted history publishes what its first commit holds.
func TestARootCommitMergedIntoTheRangeIsRead(t *testing.T) {
	dir, _ := based(t, nil)
	git(t, dir, "switch", "-q", "--orphan", "other")
	bad := apply(t, dir, "root", map[string]*string{"o.txt": holds(planted + "\n")})
	apply(t, dir, "clean", map[string]*string{"o.txt": holds("fine\n")})
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--allow-unrelated-histories", "-m", "merge", "other")
	code, out, errb := pushed(t, dir, "")
	refused(t, "names", bad, code, out, errb, "o.txt, line 1")
}

// A replace ref does not hide a commit of the range.
//
// What it costs when this fails: a clone's replace ref shows the check a clean commit and pushes the other.
func TestAReplaceRefHidesNoCommitOfTheRange(t *testing.T) {
	dir, base := based(t, nil)
	bad := apply(t, dir, "add", map[string]*string{"a.txt": holds(planted + "\n")})
	apply(t, dir, "remove", map[string]*string{"a.txt": nil})
	clean := git(t, dir, "commit-tree", base+"^{tree}", "-p", base, "-m", "clean")
	git(t, dir, "replace", bad, clean)
	code, out, errb := pushed(t, dir, "")
	refused(t, "names", bad, code, out, errb, "a.txt, line 1")
}

// A push of several clean commits, one of them a merge of a base that moved, stays green.
//
// What it costs when this fails: every branch that merges main is refused.
func TestACleanPushThatMergedTheBaseStaysGreen(t *testing.T) {
	dir, _ := based(t, map[string]*string{"f.txt": holds("1\n2\n3\n4\n5\n")})
	remote := apply(t, dir, "mine", map[string]*string{"f.txt": holds("mine\n2\n3\n4\n5\n")})
	git(t, dir, "switch", "-q", "main")
	// The base holds text the check refuses, public already.
	moved := apply(t, dir, "theirs", map[string]*string{"f.txt": holds("1\n2\n3\n4\ntheirs\n"), "old.txt": holds(planted + "\n")})
	git(t, dir, "update-ref", "refs/remotes/origin/main", moved)
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "-m", "merge main", "main")
	apply(t, dir, "after", map[string]*string{"g.txt": holds("fine\n")})
	_, out, errb := pushed(t, dir, "")
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("new ref:\nout %s\nerr %s", out, errb)
	}
	// On the ref the remote holds, the net diff still reads what the merge brought, as before: a clean one passes.
	git(t, dir, "rm", "-q", "old.txt")
	git(t, dir, "commit", "-q", "-m", "drop")
	_, out, errb = pushed(t, dir, remote)
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("existing ref:\nout %s\nerr %s", out, errb)
	}
}

// A shallow clone, which may not hold the range, is exit 2, never a pass.
//
// What it costs when this fails: a push is passed over commits the check never saw.
func TestAShallowCloneIsExit2(t *testing.T) {
	src, _ := based(t, nil)
	apply(t, src, "two", map[string]*string{"a.txt": holds("fine\n")})
	dir := filepath.Join(t.TempDir(), "shallow")
	git(t, src, "clone", "-q", "--depth=1", "--branch=topic", "file://"+filepath.ToSlash(src), dir)
	head := git(t, dir, "rev-parse", "HEAD")
	code, out, errb := leak(t, dir, RefsVar+"="+head+":"+head, "NAMES_FILE="+namesFile(t))
	if code != 2 {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A clean push of 50 commits passes both steps, and its time is logged beside that of the same tree pushed as one
// commit, which is what was read of any push before each commit was. The times are a record, not a limit.
//
// What it costs when this fails: a long push is refused, or what each commit costs goes unmeasured.
func TestTheTimeOfAFiftyCommitPush(t *testing.T) {
	dir, base := based(t, nil)
	for i := range 50 {
		apply(t, dir, fmt.Sprintf("step %d", i), map[string]*string{fmt.Sprintf("f%d.txt", i%5): holds(fmt.Sprintf("line %d\n", i))})
	}
	timed := func(label string) {
		start := time.Now()
		_, out, errb := pushed(t, dir, "")
		t.Logf("%s: %v to the secrets step", label, time.Since(start).Round(time.Millisecond))
		if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
			t.Errorf("%s: a clean push passes both steps:\nout %s\nerr %s", label, out, errb)
		}
	}
	timed("50 commits")
	one := git(t, dir, "commit-tree", "HEAD^{tree}", "-p", base, "-m", "squashed")
	git(t, dir, "reset", "-q", "--hard", one)
	timed("the same tree as 1 commit")
}
