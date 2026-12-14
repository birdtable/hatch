package secrets

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gitrun"
)

// patchCount is the count of commits as the patch gave it, which rangeCount no longer reads: a commit counts at its
// first hunk of a file that is not deleted. It is the oracle the streamed count is held to.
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

// The count of a range, read as a stream with no cap on what git prints, is the count the patch gives, for every
// kind of change secrets counts or leaves out: text, a binary read as text, a rename, a delete, lines only removed,
// a mode change, an empty file, and a merge.
//
// What it costs when this fails: the count differs from gitleaks's, so a range that gitleaks scanned in full is
// red, or one it skipped is green.
func TestTheStreamedCountIsThePatchCountForEveryKindOfChange(t *testing.T) {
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
		got, err := rangeCount(t.Context(), g, dir, emptyTreeSHA1, rng)
		if err != nil || got != want {
			t.Errorf("%s: streamed count %d, %v; the patch gives %d", rng, got, err, want)
		}
	}
}

// The count has no ceiling to name: a range whose patch is far larger than the old 1 GiB cap would need is counted
// from what git prints per file, so a repository's size never makes the count red. Here a range of 200 files of
// about a megabyte each, 200 MB of patch, is counted exactly with no bound given.
//
// What it costs when this fails: a push of a large vendored tree is red for its size alone.
func TestARangeWithALargePatchIsCountedWithNoBound(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"seed.txt": "seed\n"})
	files := map[string]string{}
	chunk := strings.Repeat("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde\n", 1<<14)
	for i := range 200 {
		files["big/"+strings.Repeat("x", 1)+string(rune('a'+i%26))+strings.Repeat("y", i/26)+".txt"] = chunk
	}
	commit(t, dir, "a large add", files)
	commit(t, dir, "a small one", map[string]string{"small.txt": "small\n"})
	g, err := gitrun.Open(gitTimeout, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, err := rangeCount(t.Context(), g, dir, emptyTreeSHA1, "HEAD~2..HEAD")
	if err != nil || got != 2 {
		t.Fatalf("a large patch: %d commits, %v, want 2", got, err)
	}
}
