package secrets

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/testgit"
)

// patchCount is the count of commits as the patch gave it, which rangeCount no longer reads: a commit counts at its
// first hunk of a file that is not deleted. It is the oracle the count is held to.
func patchCount(ctx context.Context, t *testing.T, g gitrun.Git, top, rng string) int {
	t.Helper()
	g.MaxOutput = 64 << 20
	res, err := g.Run(ctx, top, "--attr-source="+emptyTreeSHA1, "log", binaryAsText, mergeDiffs, noRenames, "-p", "-U0", "--no-color", "--no-ext-diff", "--no-textconv", "--format=commit %H", rng)
	if err != nil || res.Code != 0 {
		t.Fatalf("the patch of %s: %v (exit %d)", rng, err, res.Code)
	}
	n, counted, deleted := 0, false, false
	for line := range bytes.SplitSeq(res.Stdout, []byte("\n")) {
		switch {
		case bytes.HasPrefix(line, []byte("commit ")):
			counted, deleted = false, false
		case bytes.HasPrefix(line, []byte("diff --git ")):
			deleted = false
		case bytes.HasPrefix(line, []byte("deleted file mode ")):
			deleted = true
		case bytes.HasPrefix(line, []byte("@@")) && !deleted && !counted:
			counted = true
			n++
		}
	}
	return n
}

// The count of a range, read from git's file lines, is the count the patch gives, for every
// kind of change secrets counts or leaves out: text, a binary read as text, a rename, a delete, lines only removed,
// a mode change, an empty file, and a merge.
//
// What it costs when this fails: the count differs from gitleaks's, so a range that gitleaks scanned in full is
// red, or one it skipped is green.
func TestTheCountFromFileLinesIsThePatchCountForEveryKindOfChange(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("a line of text\n", 20)
	dir := repo(t, map[string]string{"a.txt": body})
	g, err := gitrun.Open(gitTimeout, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "text and a binary", map[string]string{"b.txt": "two\n", "bin.dat": "\x00\x01\x02 binary \x00\n"})
	gitT(t, dir, "mv", "a.txt", "moved.txt")
	gitT(t, dir, "commit", "-q", "-m", "a rename with an edit")
	commit(t, dir, "an edit after the rename", map[string]string{"moved.txt": body + "one more\n"})
	gitT(t, dir, "rm", "-q", "b.txt")
	gitT(t, dir, "commit", "-q", "-m", "a delete")
	commit(t, dir, "only lines removed", map[string]string{"moved.txt": "a line of text\n"})
	gitT(t, dir, "update-index", "--chmod=+x", "moved.txt")
	gitT(t, dir, "commit", "-q", "-m", "a mode change")
	commit(t, dir, "an empty file", map[string]string{"empty.txt": ""})
	gitT(t, dir, "rm", "-q", "bin.dat")
	commit(t, dir, "a delete beside an add", map[string]string{"c.txt": "three\n"})
	gitT(t, dir, "checkout", "-q", "-b", "side")
	commit(t, dir, "on the side", map[string]string{"side.txt": "side\n"})
	gitT(t, dir, "checkout", "-q", "main")
	commit(t, dir, "on main", map[string]string{"main.txt": "main\n"})
	gitT(t, dir, "merge", "-q", "--no-ff", "-m", "a merge", "side")
	for _, rng := range []string{"HEAD~1..HEAD", "HEAD~3..HEAD", "HEAD~6..HEAD", "HEAD~8..HEAD", "HEAD~9..HEAD"} {
		want := patchCount(t.Context(), t, g, dir, rng)
		got, err := rangeCount(t.Context(), g, dir, emptyTreeSHA1, rng, maxRaw)
		if err != nil || got != want {
			t.Errorf("%s: count %d, %v; the patch gives %d", rng, got, err, want)
		}
	}
}

// A range whose file lines are past the bound is red, naming the bound and what was read, however small the
// files are; the same range is counted when the bound is its own size. The bound is on the lines git prints for
// the files, never on their text.
//
// What it costs when this fails: a count of part of the lines is taken for the whole, or a refusal does not say
// which limit a repository met.
func TestARangePastTheBoundOfFileLinesIsRedByName(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := range 50 {
		files["f"+strings.Repeat("y", i)+".txt"] = "a line\n"
	}
	dir := repo(t, map[string]string{"seed.txt": "seed\n"})
	commit(t, dir, "fifty files", files)
	g, err := gitrun.Open(gitTimeout, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, err := rangeCount(t.Context(), g, dir, emptyTreeSHA1, "HEAD~1..HEAD", maxRaw)
	if err != nil || got != 1 {
		t.Fatalf("inside the bound: %d commits, %v, want 1", got, err)
	}
	got, err = rangeCount(t.Context(), g, dir, emptyTreeSHA1, "HEAD~1..HEAD", 500)
	if err == nil || got != 0 || !strings.Contains(err.Error(), "of at most 500") {
		t.Fatalf("past the bound: %d commits, %v, want an error naming the bound", got, err)
	}
}

// A file made a link to its own text, and a link made a file with the same bytes, keep the blob and change the
// type: the patch shows each as a deletion and a creation, so each counts, as it does for gitleaks.
//
// What it costs when this fails: a commit gitleaks reads is not counted, so a range is red for the one commit, or
// a commit gitleaks fails to read is offset by it and goes green.
func TestATypeChangeThatKeepsTheBlobIsCountedAsThePatchCountsIt(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "x\n"})
	g, err := gitrun.Open(gitTimeout, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	blob := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "-w", "a.txt"))
	gitT(t, dir, "update-index", "--cacheinfo", "120000,"+blob+",a.txt")
	gitT(t, dir, "commit", "-q", "-m", "a file made a link to its text")
	gitT(t, dir, "update-index", "--cacheinfo", "100644,"+blob+",a.txt")
	gitT(t, dir, "commit", "-q", "-m", "a link made a file again")
	for _, rng := range []string{"HEAD~1..HEAD", "HEAD~2..HEAD"} {
		want := patchCount(t.Context(), t, g, dir, rng)
		got, err := rangeCount(t.Context(), g, dir, emptyTreeSHA1, rng, maxRaw)
		if err != nil || got != want {
			t.Errorf("%s: count %d, %v; the patch gives %d", rng, got, err, want)
		}
	}
}
