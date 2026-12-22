package leak

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	files := map[string]*string{"README": new("hello\n")}
	maps.Copy(files, base)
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
func refused(t *testing.T, step, commit string, code int, text string, wants ...string) {
	t.Helper()
	if code != 1 || !strings.Contains(text, step+" refused") {
		t.Fatalf("want %s refused: exit %d\n%s", step, code, text)
	}
	for _, want := range append(wants, "commit "+commit+", ", "has to be rewritten") {
		if !strings.Contains(text, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(strings.ToLower(text), planted) {
		t.Errorf("the refusal printed the text it found:\n%s", text)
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
			remote = apply(t, dir, "earlier", map[string]*string{"earlier.txt": new("fine\n")})
		}
		bad := apply(t, dir, "add", first)
		apply(t, dir, "remove", second)
		code, out, errb := steppedPush(t, dir, remote, step)
		refused(t, step, bad, code, out+errb, wants...)
	}
}

// A listed name one commit of a push adds and a later one removes is refused: the push publishes both commits.
//
// What it costs when this fails: a private name is readable in a public repository's history.
func TestANameAddedAndRemovedInOnePushIsRefused(t *testing.T) {
	t.Parallel()
	addedThenRemoved(t, "names",
		map[string]*string{"a.txt": new("fine\nsay " + planted + "\n")},
		map[string]*string{"a.txt": new("fine\n")},
		"a.txt, line 2: a name on the private list")
}

// The same for a home path, at the public-text step.
//
// What it costs when this fails: a home folder's owner is readable in the history.
func TestAHomePathAddedAndRemovedInOnePushIsRefused(t *testing.T) {
	t.Parallel()
	addedThenRemoved(t, "public-text",
		map[string]*string{"a.txt": new(plantedHome)},
		map[string]*string{"a.txt": new("fine\n")},
		"a.txt, line 1: a home folder path")
}

// A file one commit adds and a later one deletes is read.
//
// What it costs when this fails: a deleted notes file stays readable in the history.
func TestAFileAddedAndDeletedInOnePushIsRead(t *testing.T) {
	t.Parallel()
	addedThenRemoved(t, "names",
		map[string]*string{"gone.txt": new(planted + "\n")},
		map[string]*string{"gone.txt": nil},
		"gone.txt, line 1: a name on the private list")
}

// A path that is itself a hit, gone by the pushed head, is read and given by its number.
//
// What it costs when this fails: a file's name stays in the history.
func TestAPathNameRemovedInOnePushIsRead(t *testing.T) {
	t.Parallel()
	addedThenRemoved(t, "names",
		map[string]*string{planted + ".txt": new("fine\n")},
		map[string]*string{planted + ".txt": nil},
		"the path of file 1")
}

// A binary file one commit adds and a later one deletes is read.
//
// What it costs when this fails: a binary that holds a name stays in the history.
func TestABinaryFileAddedAndDeletedInOnePushIsRead(t *testing.T) {
	t.Parallel()
	addedThenRemoved(t, "names",
		map[string]*string{"blob.bin": new("\x00\x01" + planted + "\x00")},
		map[string]*string{"blob.bin": nil},
		"blob.bin")
}

// A line written only in a merge's conflict resolution, and removed by a later commit, is read.
//
// What it costs when this fails: a name typed while resolving a conflict is published unread.
func TestANameInAMergeResolutionThatIsRemovedIsRead(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"f.txt": new("one\n")})
	remote := apply(t, dir, "ours", map[string]*string{"f.txt": new("ours\n")})
	git(t, dir, "switch", "-q", "-c", "side", "main")
	apply(t, dir, "theirs", map[string]*string{"f.txt": new("theirs\n")})
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-ff", "-s", "ours", "--no-commit", "side")
	merged := apply(t, dir, "merge", map[string]*string{"f.txt": new("both " + planted + "\n")})
	apply(t, dir, "remove", map[string]*string{"f.txt": new("both\n")})
	code, out, errb := pushed(t, dir, remote)
	refused(t, "names", merged, code, out+errb, "f.txt, line 1: a name on the private list")
}

// A name in a commit message alone is refused. This was so before the range was read commit by commit.
//
// What it costs when this fails: a message publishes a name.
func TestANameInACommitMessageAloneIsRefused(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	bad := apply(t, dir, "about "+planted, nil)
	apply(t, dir, "more", map[string]*string{"a.txt": new("fine\n")})
	code, out, errb := steppedPush(t, dir, "", "names")
	refused(t, "names", bad, code, out+errb, "message line 1")
}

// An exempted file is left out only at a commit where it has the exempted blob: an earlier version is read.
//
// What it costs when this fails: an exemption for one version of a file passes every version before it.
func TestAnEarlierVersionOfAnExemptedFileIsRead(t *testing.T) {
	t.Parallel()
	exempted := "the exempted text\n"
	scratch := t.TempDir()
	gittest.Init(t, scratch, "-b", "main")
	apply(t, scratch, "x", map[string]*string{"doc.txt": &exempted})
	blob := git(t, scratch, "rev-parse", "HEAD:doc.txt")
	dir, _ := based(t, map[string]*string{exemptFile: new(blob + " doc.txt\n")})
	bad := apply(t, dir, "draft", map[string]*string{"doc.txt": new(planted + "\n")})
	apply(t, dir, "final", map[string]*string{"doc.txt": &exempted})
	code, out, errb := steppedPush(t, dir, "", "names")
	refused(t, "names", bad, code, out+errb, "doc.txt, line 1")
}

// A commit only a second remote holds is not public, so it is read.
//
// What it costs when this fails: a commit fetched from a private fork is pushed unread.
func TestACommitOnASecondRemoteIsStillRead(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	bad := apply(t, dir, "add", map[string]*string{"a.txt": new(planted + "\n")})
	git(t, dir, "update-ref", "refs/remotes/private/fix", bad)
	apply(t, dir, "remove", map[string]*string{"a.txt": nil})
	code, out, errb := steppedPush(t, dir, "", "names")
	refused(t, "names", bad, code, out+errb, "a.txt, line 1")
}

// A root commit of an unrelated history merged into the branch is read over the empty tree.
//
// What it costs when this fails: a grafted history publishes what its first commit holds.
func TestARootCommitMergedIntoTheRangeIsRead(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	git(t, dir, "switch", "-q", "--orphan", "other")
	bad := apply(t, dir, "root", map[string]*string{"o.txt": new(planted + "\n")})
	apply(t, dir, "clean", map[string]*string{"o.txt": new("fine\n")})
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--allow-unrelated-histories", "-m", "merge", "other")
	code, out, errb := steppedPush(t, dir, "", "names")
	refused(t, "names", bad, code, out+errb, "o.txt, line 1")
}

// A replace ref does not hide a commit of the range.
//
// What it costs when this fails: a clone's replace ref shows the check a clean commit and pushes the other.
func TestAReplaceRefHidesNoCommitOfTheRange(t *testing.T) {
	t.Parallel()
	dir, base := based(t, nil)
	bad := apply(t, dir, "add", map[string]*string{"a.txt": new(planted + "\n")})
	apply(t, dir, "remove", map[string]*string{"a.txt": nil})
	clean := git(t, dir, "commit-tree", base+"^{tree}", "-p", base, "-m", "clean")
	git(t, dir, "replace", bad, clean)
	code, out, errb := steppedPush(t, dir, "", "names")
	refused(t, "names", bad, code, out+errb, "a.txt, line 1")
}

// A push of several clean commits, one of them a merge of a base that moved, stays green.
//
// What it costs when this fails: every branch that merges main is refused.
func TestACleanPushThatMergedTheBaseStaysGreen(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"f.txt": new("1\n2\n3\n4\n5\n")})
	remote := apply(t, dir, "mine", map[string]*string{"f.txt": new("mine\n2\n3\n4\n5\n")})
	git(t, dir, "switch", "-q", "main")
	// The base holds text the check refuses, public already.
	moved := apply(t, dir, "theirs", map[string]*string{"f.txt": new("1\n2\n3\n4\ntheirs\n"), "old.txt": new(planted + "\n")})
	git(t, dir, "update-ref", "refs/remotes/origin/main", moved)
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "-m", "merge main", "main")
	apply(t, dir, "after", map[string]*string{"g.txt": new("fine\n")})
	_, out, errb := steppedPush(t, dir, "", "public-text", "names")
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("new ref:\nout %s\nerr %s", out, errb)
	}
	// On the ref the remote holds, the net diff still reads what the merge brought, as before: a clean one passes.
	git(t, dir, "rm", "-q", "old.txt")
	git(t, dir, "commit", "-q", "-m", "drop")
	_, out, errb = steppedPush(t, dir, remote, "public-text", "names")
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("existing ref:\nout %s\nerr %s", out, errb)
	}
}

// A shallow clone, which may not hold the range, is exit 2, never a pass.
//
// What it costs when this fails: a push is passed over commits the check never saw.
func TestAShallowCloneIsExit2(t *testing.T) {
	t.Parallel()
	src, _ := based(t, nil)
	apply(t, src, "two", map[string]*string{"a.txt": new("fine\n")})
	dir := filepath.Join(t.TempDir(), "shallow")
	git(t, src, "clone", "-q", "--depth=1", "--branch=topic", "file://"+filepath.ToSlash(src), dir)
	head := git(t, dir, "rev-parse", "HEAD")
	code, out, errb := leak(t, dir, RefsVar+"="+head+":"+head, "NAMES_FILE="+namesFile(t))
	if code != 2 {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A clean push of 5 commits passes both steps.
//
// What it costs when this fails: a push of several commits is refused though none of them holds a hit.
func TestACleanPushOfFiveCommitsPassesBothSteps(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	for i := range 5 {
		apply(t, dir, fmt.Sprintf("step %d", i), map[string]*string{fmt.Sprintf("f%d.txt", i): new(fmt.Sprintf("line %d\n", i))})
	}
	_, out, errb := steppedPush(t, dir, "", "public-text", "names")
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("a clean push passes both steps:\nout %s\nerr %s", out, errb)
	}
}

// A merge is refused for a line only it wrote, never for one a parent holds: the base's published line in a file the
// branch also changed is not the merge's, though the file differs from both parents.
//
// What it costs when this fails: a branch that merged the base cannot be pushed.
func TestAMergeOfABaseLineIntoAChangedFileStaysGreen(t *testing.T) {
	t.Parallel()
	lines := "a\nb\nc\nd\ne\nf\ng\n"
	for _, published := range []string{planted + "\n", plantedHome} {
		dir, _ := based(t, map[string]*string{"f.txt": new(lines)})
		apply(t, dir, "ours", map[string]*string{"f.txt": new("A\n" + lines[2:])})
		git(t, dir, "switch", "-q", "main")
		sha := apply(t, dir, "theirs", map[string]*string{"f.txt": new(lines + published)})
		git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
		git(t, dir, "switch", "-q", "topic")
		git(t, dir, "merge", "-q", "--no-ff", "-m", "merge main", "main")
		_, out, errb := steppedPush(t, dir, "", "public-text", "names")
		if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
			t.Errorf("a parent's line is not the merge's:\nout %s\nerr %s", out, errb)
		}
	}
}

// An octopus merge is refused for a line only it wrote, and not for one a single parent holds.
//
// What it costs when this fails: a line written in a merge of three is published unread, or the merge never pushes.
func TestAnOctopusIsReadForItsOwnLinesAlone(t *testing.T) {
	t.Parallel()
	for _, own := range []bool{true, false} {
		dir, base := based(t, map[string]*string{"f.txt": new("a\n")})
		var sides []string
		for _, side := range []string{"one", "two"} {
			git(t, dir, "switch", "-q", "-c", side, base)
			apply(t, dir, side, map[string]*string{side + ".txt": new(side + "\n")})
			sides = append(sides, side)
		}
		if !own {
			git(t, dir, "switch", "-q", "main")
			sha := apply(t, dir, "published", map[string]*string{"f.txt": new("a\n" + planted + "\n")})
			git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
			sides = append(sides, "main")
		}
		git(t, dir, "switch", "-q", "topic")
		apply(t, dir, "ours", map[string]*string{"ours.txt": new("ours\n")})
		git(t, dir, append([]string{"merge", "-q", "--no-commit"}, sides...)...)
		if own {
			merge := apply(t, dir, "octopus", map[string]*string{"f.txt": new("a\n" + planted + "\n")})
			apply(t, dir, "remove", map[string]*string{"f.txt": new("a\n")})
			code, out, errb := steppedPush(t, dir, "", "public-text", "names")
			refused(t, "names", merge, code, out+errb, "f.txt, line 2")
			continue
		}
		git(t, dir, "commit", "-q", "-m", "octopus")
		_, out, errb := steppedPush(t, dir, "", "public-text", "names")
		if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
			t.Errorf("one parent's line is not the merge's:\nout %s\nerr %s", out, errb)
		}
	}
}

// A merge's line is its own when the other parent's version of the file is binary, which shows no lines to hold it.
//
// What it costs when this fails: text written over a binary conflict is published unread.
func TestALineAMergeWritesOverABinaryIsRead(t *testing.T) {
	t.Parallel()
	dir, base := based(t, map[string]*string{"f.dat": new("a\n")})
	git(t, dir, "switch", "-q", "-c", "side", base)
	apply(t, dir, "binary", map[string]*string{"f.dat": new("\x00\x01\n")})
	git(t, dir, "switch", "-q", "topic")
	apply(t, dir, "ours", map[string]*string{"f.dat": new("b\n")})
	git(t, dir, "merge", "-q", "--no-commit", "-s", "ours", "side")
	merge := apply(t, dir, "merge", map[string]*string{"f.dat": new("b\n" + planted + "\n")})
	apply(t, dir, "remove", map[string]*string{"f.dat": new("b\n")})
	code, out, errb := steppedPush(t, dir, "", "names")
	refused(t, "names", merge, code, out+errb, "f.dat, line 2")
}

// A line a parent holds is not the merge's when the file was renamed on either side of it.
//
// What it costs when this fails: a branch that renamed a file, or merged a base that did, cannot be pushed.
func TestAMergeAcrossARenameStaysGreen(t *testing.T) {
	t.Parallel()
	lines := "a\nb\nc\nd\ne\nf\ng\n"
	for _, onBranch := range []bool{true, false} {
		dir, _ := based(t, map[string]*string{"f.txt": new(lines)})
		if onBranch {
			git(t, dir, "mv", "f.txt", "g.txt")
			apply(t, dir, "rename", nil)
		} else {
			apply(t, dir, "ours", map[string]*string{"f.txt": new("A\n" + lines[2:])})
		}
		git(t, dir, "switch", "-q", "main")
		if !onBranch {
			git(t, dir, "mv", "f.txt", "g.txt")
		}
		name := "f.txt"
		if !onBranch {
			name = "g.txt"
		}
		sha := apply(t, dir, "theirs", map[string]*string{name: new(lines + planted + "\n")})
		git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
		git(t, dir, "switch", "-q", "topic")
		git(t, dir, "merge", "-q", "--no-ff", "-m", "merge main", "main")
		_, out, errb := steppedPush(t, dir, "", "public-text", "names")
		if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
			t.Errorf("renamed on the branch %t: a parent's line is not the merge's:\nout %s\nerr %s", onBranch, out, errb)
		}
	}
}

// A line a merge writes is held by a parent only whole: moved to another file it is the parent's, and a part of a
// parent's longer line is the merge's own. A line with a pattern's characters, or a carriage return, is found too.
//
// What it costs when this fails: a merge that only moved published text never pushes, or one that wrote a listed word
// publishes it unread.
func TestAMergeLineIsHeldByAParentOnlyWhole(t *testing.T) {
	t.Parallel()
	odd := planted + ` a.b*c[d]^e$f\g(h){i}+?|`
	for _, tc := range []struct {
		name, parent, written string
		refuse                bool
	}{
		{"moved", planted, planted, false},
		{"part of a longer line", "x" + planted + "y", planted, true},
		{"pattern characters held", odd, odd, false},
		{"pattern characters not held", strings.Replace(odd, "a.b", "aXb", 1), odd, true},
		{"carriage return held", planted + "\r", planted + "\r", false},
		{"carriage return not held", planted, planted + "\r", true},
	} {
		// Three go through a merge, which holds how a line reaches the question of its parents, a carriage return
		// kept; the others ask that question alone.
		if tc.name != "moved" && tc.name != "part of a longer line" && tc.name != "carriage return not held" {
			dir, _ := based(t, nil)
			parent := apply(t, dir, "theirs", map[string]*string{"f.txt": new(tc.parent + "\n")})
			r, _, _ := stepRunner(t, dir, nil)
			if held, err := r.held([]string{parent}, tc.written); err != nil || held == tc.refuse {
				t.Errorf("%s: held %v, %v; want %v", tc.name, held, err, !tc.refuse)
			}
			continue
		}
		dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
		apply(t, dir, "ours", map[string]*string{"g.txt": new("b\n")})
		git(t, dir, "switch", "-q", "main")
		sha := apply(t, dir, "theirs", map[string]*string{"f.txt": new(tc.parent + "\n")})
		git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
		git(t, dir, "switch", "-q", "topic")
		git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "main")
		files := map[string]*string{"g.txt": new("b\n" + tc.written + "\n")}
		if !tc.refuse {
			// Moved, not copied: the net diff adds no line, so the merge's own read alone could refuse it.
			git(t, dir, "rm", "-q", "-f", "f.txt")
			files = map[string]*string{"h.txt": new(tc.written + "\n")}
		}
		merge := apply(t, dir, "merge", files)
		code, out, errb := steppedPush(t, dir, "", "public-text", "names")
		if tc.refuse {
			refused(t, "names", merge, code, out+errb, "g.txt, line 2")
		} else if !strings.Contains(out, "names ok") {
			t.Errorf("%s: a parent holds the line:\nout %s\nerr %s", tc.name, out, errb)
		}
	}
}

// unread wants a step stopped with exit 2, the merge's commit and reason named, and the listed word in neither output.
func unread(t *testing.T, merge, want string, code int, out, errb string) {
	t.Helper()
	if code != 2 || !strings.Contains(errb, merge) || !strings.Contains(errb, want) {
		t.Errorf("want exit 2 naming commit %s and %q: exit %d\nout %s\nerr %.600s", merge, want, code, out, errb)
	}
	if strings.Contains(strings.ToLower(out+errb), planted) {
		t.Errorf("a path that is a hit was printed:\nout %.600s\nerr %.600s", out, errb)
	}
}

// A merge's file past the cap stops the push, and the file's name, a hit itself, is not printed.
//
// What it costs when this fails: the refusal prints the word the step exists to keep unprinted.
func TestAMergeReadPastTheCapPrintsNoPath(t *testing.T) {
	t.Parallel()
	name := planted + ".txt"
	dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
	ours := apply(t, dir, "ours", map[string]*string{"g.txt": new("b\n")})
	git(t, dir, "switch", "-q", "main")
	sha := apply(t, dir, "theirs", map[string]*string{"f.txt": new("c\n")})
	git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "main")
	merge := apply(t, dir, "merge", map[string]*string{name: new(strings.Repeat("x\n", 3<<20))})
	apply(t, dir, "remove", map[string]*string{name: nil})
	code, out, errb := pushed(t, dir, ours)
	unread(t, merge, "file 1 of the merge's paths: past the cap", code, out, errb)
}

// A merge's own path that cannot be asked for stops the push, and is not printed. The path is made through git's
// index alone, so that no system's file names matter.
//
// What it costs when this fails: the refusal prints the word the step exists to keep unprinted.
func TestAMergePathThatCannotBeAskedForIsNotPrinted(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
	ours := apply(t, dir, "ours", map[string]*string{"g.txt": new("b\n")})
	git(t, dir, "switch", "-q", "main")
	sha := apply(t, dir, "theirs", map[string]*string{"f.txt": new("c\n")})
	git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "main")
	blob := git(t, dir, "rev-parse", "HEAD:g.txt")
	tree := git(t, dir, "write-tree")
	git(t, dir, "-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+blob+`,a\`+planted+".txt")
	git(t, dir, "-c", "core.protectNTFS=false", "commit", "-q", "-m", "merge")
	merge := git(t, dir, "rev-parse", "HEAD")
	// Removed again, so that the net diff, which the hooks step lists, holds no such path. The tree from before is
	// read back, which names no path: Windows's git takes the backslash of a named one as a folder's end.
	git(t, dir, "-c", "core.protectNTFS=false", "read-tree", tree)
	git(t, dir, "commit", "-q", "-m", "remove")
	code, out, errb := pushed(t, dir, ours)
	unread(t, merge, "the merge's paths cannot be read: a path that cannot be asked for", code, out, errb)
}

// oddPath commits a file at name, holding body, through git's index alone, so that no system's file names matter,
// and returns the commit and the tree from before it.
func oddPath(t *testing.T, dir, name, body string) (string, string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "body"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	blob := git(t, dir, "hash-object", "-w", "body")
	tree := git(t, dir, "write-tree")
	git(t, dir, "-c", "core.protectNTFS=false", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+name)
	git(t, dir, "-c", "core.protectNTFS=false", "commit", "-q", "-m", "odd")
	return git(t, dir, "rev-parse", "HEAD"), tree
}

// stopped wants a push stopped with exit 2 for a path that cannot be asked for, and the listed word in neither output.
func stopped(t *testing.T, code int, out, errb string) {
	t.Helper()
	if code != 2 || !strings.Contains(errb, "a path that cannot be asked for") {
		t.Errorf("want exit 2 for a path that cannot be asked for: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(strings.ToLower(out+errb), planted) {
		t.Errorf("a path that is a hit was printed:\nout %s\nerr %s", out, errb)
	}
}

// A binary file one commit adds and the next deletes, whose name git's tree read refuses, stops the push unnamed.
//
// What it costs when this fails: the refusal prints a name that was never published, the listed word in it.
func TestABinaryAtAnOddPathIsNotPrinted(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
	_, tree := oddPath(t, dir, planted+"\t.bin", "\x00\x01\n")
	git(t, dir, "-c", "core.protectNTFS=false", "read-tree", tree)
	// The removing commit writes a path too, or its binary files are never listed.
	if err := os.WriteFile(filepath.Join(dir, "g.txt"), []byte("c\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "g.txt")
	git(t, dir, "commit", "-q", "-m", "remove")
	code, out, errb := pushed(t, dir, "")
	stopped(t, code, out, errb)
}

// The hooks step, which lists the net diff first, prints no name of it either.
//
// What it costs when this fails: the same, from the step before the ones that keep a hit's path unprinted.
func TestAnOddPathInTheNetDiffIsNotPrinted(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
	oddPath(t, dir, `a\`+planted+".txt", "b\n")
	code, out, errb := pushed(t, dir, "")
	stopped(t, code, out, errb)
}

// git ends the +++ line of a path that holds a space with a tab, which is no part of the path: a merge's line in
// such a file is looked for in the parents' file of that name.
//
// What it costs when this fails: a push that merged the base cannot run, and a refusal cannot name the file.
func TestAMergeInAFileWhoseNameHoldsASpaceIsRead(t *testing.T) {
	t.Parallel()
	const name = "a b.txt"
	dir, _ := based(t, map[string]*string{name: new("1\n2\n3\n4\n5\n6\n7\n")})
	apply(t, dir, "mine", map[string]*string{name: new("mine\n2\n3\n4\n5\n6\n7\n")})
	git(t, dir, "switch", "-q", "main")
	sha := apply(t, dir, "theirs", map[string]*string{name: new("1\n2\n3\n4\n5\n6\n" + planted + "\n")})
	git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-edit", "main")
	if code, out, errb := steppedPush(t, dir, "", "public-text", "names"); !strings.Contains(out, "names ok") {
		t.Errorf("the base holds the line: exit %d\nout %s\nerr %s", code, out, errb)
	}

	git(t, dir, "switch", "-q", "main")
	next := apply(t, dir, "more", map[string]*string{"c.txt": new("c\n")})
	git(t, dir, "update-ref", "refs/remotes/origin/main", next)
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "main")
	merge := apply(t, dir, "merge", map[string]*string{name: new("mine\n2\n3 " + planted + "\n4\n5\n6\n" + planted + "\n")})
	code, out, errb := steppedPush(t, dir, "", "public-text", "names")
	refused(t, "names", merge, code, out+errb, name+", line 3")
}

// A name that itself ends in a tab is quoted by git, and keeps it: only the tab git adds after the name is taken
// off.
func TestTheTabGitAddsAfterAPathIsNoPartOfIt(t *testing.T) {
	t.Parallel()
	for header, want := range map[string]string{
		"+++ b/a b.txt\t":    "a b.txt",
		"+++ \"b/a b\\t\"\t": "a b\t",
		"+++ \"b/ab\\t\"":    "ab\t",
		"+++ b/ab.txt":       "ab.txt",
	} {
		files, _, err := scanDiffAllowing(nil, "diff --git x y\n"+header+"\n", nil, nil)
		if err != nil || len(files) != 1 || files[0] != want {
			t.Errorf("%q: files %q, err %v, want %q", header, files, err, want)
		}
	}
}
