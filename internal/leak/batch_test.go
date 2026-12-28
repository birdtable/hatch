package leak

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
)

// patchCap is the most one read of a patch may print: go-gitrun's cap, which it does not export. holdsPatchCap holds
// this number to what go-gitrun does.
const patchCap = 4<<20 + 16<<10 // BREAK 6

const (
	// quarterPastCap is the size of each of four files whose patch is past the cap together and under it for two.
	quarterPastCap = patchCap/4 + 64<<10
	// smallCap is a cap a test sets (leakPast), so that a small change passes it.
	smallCap = 64 << 10
	// quarterPastSmall and halfPastSmall are quarterPastCap's kind for smallCap, of four files and of two.
	quarterPastSmall = smallCap/4 + 4<<10
	halfPastSmall    = smallCap/2 + 4<<10
)

// filler is about size bytes of ordinary lines.
func filler(size int) string {
	const line = "a line of ordinary filler text\n"
	return strings.Repeat(line, size/len(line))
}

// longFiller is at least size bytes of ordinary lines of 1 KiB each. A read's cap counts bytes, and a long line keeps the
// count of lines the scan reads low.
func longFiller(size int) string {
	line := strings.Repeat("a line of ordinary filler text ", 33) + "\n"
	return strings.Repeat(line, (size+len(line)-1)/len(line))
}

// holdsPatchCap wants go-gitrun to read a patch just under patchCap in one read, and to refuse one just over it, which
// is then read in two. The test at go-gitrun's own cap takes its sizes from patchCap.
//
// What it costs when this fails: go-gitrun's cap moved, and a test that means to split a read may no longer split one.
func holdsPatchCap(t *testing.T) {
	t.Helper()
	g, err := gitrun.OpenLogin(time.Minute, gitrun.MaxListing)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		size int
		past bool
	}{{patchCap - 8<<10, false}, {patchCap, true}} {
		dir, base := based(t, nil)
		head := apply(t, dir, "add", map[string]*string{"a.txt": new(longFiller(c.size))})
		top, err := g.Top(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = g.R.Patch(context.Background(), top, base, head)
		if past := errors.Is(err, gg.ErrPastCap); past != c.past || (!past && err != nil) {
			t.Errorf("a file of %d bytes: past the cap %t, want %t: %v", c.size, past, c.past, err)
		}
	}
}

// leakPast is leak with a patch read past smallCap refused as go-gitrun refuses one past its own. It wants a read
// refused, or the change passed no cap and the test proved nothing about batches.
//
// What it costs when this fails: a test that means to split a read no longer does, and stays green.
func leakPast(t *testing.T, dir string, env ...string) (int, string, string) {
	t.Helper()
	past := 0
	code, out, errb := leakRead(t, dir, func(size int) bool {
		if size <= smallCap {
			return false
		}
		past++
		return true
	}, named(env)...)
	if past == 0 {
		t.Errorf("no read passed the cap of %d bytes:\nout %.600s\nerr %.600s", smallCap, out, errb)
	}
	return code, out, errb
}

// many is count files of about size bytes each, with names long enough that all are past one batch of pathspec, and
// the name of the last in the order git lists them.
func many(count, size int) (files map[string]string, last string) {
	files = map[string]string{}
	for i := range count {
		last = fmt.Sprintf("data/%s-%03d.txt", strings.Repeat("n", 120), i)
		files[last] = longFiller(size)
	}
	return files, last
}

// decisionWord is a text public-text refuses, written so that this file does not hold it.
const decisionWord = "PD" + "-225"

// holdsNone wants no text of texts in either output.
func holdsNone(t *testing.T, out, errb string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(out, text) || strings.Contains(errb, text) {
			t.Errorf("the output printed %q:\nout %.600s\nerr %.600s", text, out, errb)
		}
	}
}

// scanned wants public-text and names to have passed. The secrets step after them is red in a repository whose base
// pins no gitleaks, as these are.
func scanned(t *testing.T, out, errb string) {
	t.Helper()
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("a clean change was not passed:\nout %.2000s\nerr %.2000s", out, errb)
	}
}

// Many files whose patch is past the cap together, and no file by itself, pass every step when clean, and are
// refused when the last of them holds a listed text: at public-text, and at names for a push public-text passes.
//
// What it costs when this fails: a large clean change cannot be pushed, or a batch goes unread.
func TestManyFilesPastTheCapAreReadInBatches(t *testing.T) {
	t.Parallel()
	list, name := namesList(t)
	// The first batch of pathspec holds 56 of these names, and the patch of those files alone is past the cap.
	files, last := many(70, 1<<10)
	pin := map[string]string{"tools/gitleaks.mod": string(ownMod), "tools/gitleaks.sum": string(ownSum)}
	dir, refs := exemptRepo(t, pin, files)
	code, out, errb := leakPast(t, dir, RefsVar+"="+refs, list)
	if code != 0 || !strings.Contains(out, "secrets ok") {
		t.Fatalf("clean: exit %d\nout %.2000s\nerr %.2000s", code, out, errb)
	}
	for _, c := range []struct{ text, refused, want string }{
		{decisionWord, "public-text refused", "a decision id"},
		{name, "names refused", "a name on the private list"},
	} {
		hit := maps.Clone(files)
		hit[last] += "say " + c.text + "\n"
		dir, refs := push(t, hit, "add the data")
		code, out, errb := leakPast(t, dir, RefsVar+"="+refs, list)
		if code != 1 || !strings.Contains(out, c.refused) || !strings.Contains(errb, last) || !strings.Contains(errb, c.want) {
			t.Errorf("%s: exit %d\nout %.2000s\nerr %.2000s", c.refused, code, out, errb)
		}
		holdsNone(t, out, errb, c.text)
	}
}

// A few large files with short names are all in one batch by the bytes of their names: the batch is split until git
// prints it under the cap. For a plain commit.
//
// What it costs when this fails: a few large files cannot be pushed.
func TestAFewLargeFilesAreSplitIntoReadsUnderTheCap(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d"} {
		files[n+".txt"] = longFiller(quarterPastSmall)
	}
	dir, refs := push(t, files, "add the data")
	list, _ := namesList(t)
	_, out, errb := leakPast(t, dir, RefsVar+"="+refs, list)
	scanned(t, out, errb)
	files["d.txt"] += "say " + decisionWord + "\n"
	dir, refs = push(t, files, "add the data")
	code, out, errb := leakPast(t, dir, RefsVar+"="+refs, list)
	if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "d.txt") {
		t.Errorf("a listed text: exit %d\nout %.2000s\nerr %.2000s", code, out, errb)
	}
	holdsNone(t, out, errb, decisionWord)
}

// The same for a merge's own files. The merged files are removed after, so that the refusal can only be the merge's.
//
// What it costs when this fails: a merge that writes a few large files cannot be pushed, or goes unread.
func TestAMergeOfAFewLargeFilesIsSplitIntoReadsUnderTheCap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, extra string }{{"clean", ""}, {"listed", "say " + decisionWord + "\n"}} {
		dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
		ours := apply(t, dir, "ours", map[string]*string{"g.txt": new("b\n")})
		git(t, dir, "switch", "-q", "main")
		sha := apply(t, dir, "theirs", map[string]*string{"f.txt": new("c\n")})
		git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
		git(t, dir, "switch", "-q", "topic")
		git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "main")
		added, removed := map[string]*string{}, map[string]*string{}
		for _, n := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
			added[n], removed[n] = new(longFiller(quarterPastSmall)), nil
		}
		added["d.txt"] = new(*added["d.txt"] + c.extra)
		merge := apply(t, dir, "merge", added)
		if c.extra != "" {
			apply(t, dir, "remove", removed)
		}
		code, out, errb := leakPast(t, dir, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+ours, "NAMES_FILE="+namesFile(t))
		if c.extra == "" {
			scanned(t, out, errb)
			continue
		}
		refused(t, "public-text", merge, code, out+errb, "d.txt", "a decision id")
	}
}

// One file past the cap among small ones stays refused, and its path, a hit itself, is not printed.
//
// What it costs when this fails: a file nobody read passes, or the refusal prints the word it keeps holdsNone.
func TestOneFilePastTheCapAmongSmallOnesIsStillRed(t *testing.T) {
	t.Parallel()
	list, _ := namesList(t)
	files := map[string]string{planted + ".txt": pastCap()}
	for i := range 20 {
		files[fmt.Sprintf("small-%02d.txt", i)] = "fine\n"
	}
	dir, refs := push(t, files, "add the data")
	code, out, errb := leak(t, dir, RefsVar+"="+refs, list)
	if code != 2 || strings.Contains(out, "public-text ok") || !strings.Contains(errb, "git printed more than its cap") {
		t.Errorf("exit %d\nout %.2000s\nerr %.2000s", code, out, errb)
	}
	holdsNone(t, strings.ToLower(out), strings.ToLower(errb), planted)
}

// Two commits, each under the cap, whose net diff is over it, pass when clean.
//
// What it costs when this fails: a range of ordinary commits cannot be pushed.
func TestANetDiffPastTheCapIsReadInBatches(t *testing.T) {
	t.Parallel()
	dir, base := based(t, nil)
	apply(t, dir, "one", map[string]*string{"a.txt": new(longFiller(halfPastSmall))})
	apply(t, dir, "two", map[string]*string{"b.txt": new(longFiller(halfPastSmall))})
	_, out, errb := leakPast(t, dir, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+base, "NAMES_FILE="+namesFile(t))
	scanned(t, out, errb)
}

// Past the cap, a file the base ref exempts and a binary file stay out of the batches, and a listed text beside them
// is refused.
//
// What it costs when this fails: a large change that holds a pinned or a binary file cannot be pushed, or reading it
// in batches drops a file.
func TestBatchesLeaveOutExemptedAndBinaryFiles(t *testing.T) {
	t.Parallel()
	exempted := longFiller(smallCap+4<<10) + "say " + decisionWord + "\n"
	binary := "\x00\x01\x02" + longFiller(smallCap+4<<10)
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	exempt := map[string]string{exemptFile: blobID(t, probe, exempted) + " pinned.dat\n"}
	files := map[string]string{"pinned.dat": exempted, "blob.bin": binary}
	for _, n := range []string{"a", "b", "c", "d"} {
		files[n+".txt"] = longFiller(quarterPastSmall)
	}
	dir, refs := exemptRepo(t, exempt, files)
	_, out, errb := leakPast(t, dir, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
	scanned(t, out, errb)
	files["d.txt"] += "say " + decisionWord + "\n"
	dir, refs = exemptRepo(t, exempt, files)
	code, out, errb := leakPast(t, dir, RefsVar+"="+refs)
	if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "d.txt") {
		t.Errorf("a listed text: exit %d\nout %.2000s\nerr %.2000s", code, out, errb)
	}
}

// Past the cap, with a deletion and a rename in the same change, a listed text in the renamed file is refused: asked
// without the path it left, it is read whole.
//
// Its lines are short, so that a text of many short lines past the cap is read once in the package.
//
// It runs at go-gitrun's own cap, where the other tests of the split set a small one (leakPast): it holds patchCap to
// what go-gitrun does, and a whole run to a read in batches at that size.
//
// What it costs when this fails: a file moved in a large change is not read, or the cap moved and no test said so.
func TestARenamedFileInABatchedReadIsReadWhole(t *testing.T) {
	t.Parallel()
	holdsPatchCap(t)
	dir, base := based(t, map[string]*string{"old.txt": new("say " + decisionWord + "\n"), "gone.txt": new("bye\n")})
	files := map[string]*string{"old.txt": nil, "gone.txt": nil, "moved.txt": new("say " + decisionWord + "\n")}
	for _, n := range []string{"a", "b", "c", "d"} {
		files[n+".txt"] = new(filler(quarterPastCap))
	}
	apply(t, dir, "move", files)
	code, out, errb := pushed(t, dir, base)
	if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "moved.txt") {
		t.Errorf("exit %d\nout %.2000s\nerr %.2000s", code, out, errb)
	}
	holdsNone(t, out, errb, decisionWord)
}

// A net diff past the cap that adds, changes or renames to no path, here one of thousands of deletions, stays
// refused: no read of the whole range stands in, and an empty patch is not a clean one.
//
// What it costs when this fails: a change nothing was read of passes.
func TestAReadPastTheCapWithNoPathToAskForIsStillRed(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	// 6,000 files with long paths, made in the index alone: 20 files, that folder 20 times, and that one 15 times.
	long := strings.Repeat("p", 200)
	blob := git(t, dir, "rev-parse", "HEAD:README")
	clean := git(t, dir, "write-tree")
	graft := func(prefixes int, tree string) string {
		git(t, dir, "read-tree", "--empty")
		for i := range prefixes {
			git(t, dir, "read-tree", fmt.Sprintf("--prefix=%s%02d/", long, i), tree)
		}
		return git(t, dir, "write-tree")
	}
	git(t, dir, "read-tree", "--empty")
	for i := range 20 {
		git(t, dir, "update-index", "--add", "--cacheinfo", fmt.Sprintf("100644,%s,%s%02d", blob, long, i))
	}
	all := graft(15, graft(20, git(t, dir, "write-tree")))
	// README stays in every tree, so that no commit of the range writes a path.
	readme := func() { git(t, dir, "update-index", "--add", "--cacheinfo", "100644,"+blob+",README") }
	git(t, dir, "read-tree", all)
	readme()
	git(t, dir, "commit", "-q", "-m", "many")
	base := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	// Two commits, so that the net diff is a read of its own: a commit that writes no path is not read at all.
	half := graft(7, git(t, dir, "rev-parse", all+":"+long+"00"))
	git(t, dir, "read-tree", half)
	readme()
	git(t, dir, "commit", "-q", "-m", "half")
	git(t, dir, "read-tree", clean)
	git(t, dir, "commit", "-q", "-m", "rest")
	code, out, errb := pushed(t, dir, base)
	if code != 2 || strings.Contains(out, "public-text ok") || !strings.Contains(errb, "git printed more than its cap") {
		t.Errorf("exit %d\nout %.2000s\nerr %.2000s", code, out, errb)
	}
}
