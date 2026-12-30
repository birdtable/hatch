package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// compiled is a compiled file's content: bytes with a NUL, then line, which holds no byte that text never has.
func compiled(line string) string { return "\x7fELF\x00\x00\x01\n" + line + "\n" }

// withID is a line that holds a milestone id.
const withID = "as " + milestone + " says"

// A file is binary by its new content alone: a text file that takes a binary one's place is read as text, in the net
// diff, in a later commit's patch and in a merge's, and so is the text a binary file is renamed to.
//
// What it costs when this fails: an id that only a compiled file may hold goes out in prose.
func TestATextFileAtABinaryOnesPathIsReadAsText(t *testing.T) {
	t.Parallel()
	old := map[string]*string{"a.md": new(compiled("line a\nline b\nline c\nline d\nline e\nline f"))}
	want := "a.md, line 1: a milestone id"

	dir, _ := based(t, old)
	apply(t, dir, "text", map[string]*string{"a.md": new(withID + "\n")})
	code, out, errb := steppedPush(t, dir, "", "public-text")
	if code != 1 || !strings.Contains(errb, want) {
		t.Errorf("net diff: exit %d\nout %s\nerr %s", code, out, errb)
	}

	dir, _ = based(t, old)
	bad := apply(t, dir, "text", map[string]*string{"a.md": new(withID + "\n")})
	apply(t, dir, "gone", map[string]*string{"a.md": new("x\n")})
	code, out, errb = steppedPush(t, dir, "", "public-text")
	refused(t, "public-text", bad, code, out+errb, want)

	dir, _ = based(t, old)
	apply(t, dir, "ours", map[string]*string{"z.txt": new("z\n")})
	git(t, dir, "switch", "-q", "-c", "side", "main")
	apply(t, dir, "side", map[string]*string{"q.txt": new("q\n")})
	git(t, dir, "switch", "-q", "topic")
	git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "side")
	merge := apply(t, dir, "merge", map[string]*string{"a.md": new(withID + "\n")})
	apply(t, dir, "gone", map[string]*string{"a.md": new("x\n")})
	code, out, errb = steppedPush(t, dir, "", "public-text")
	refused(t, "public-text", merge, code, out+errb, want)

	dir, _ = based(t, map[string]*string{"a.bin": old["a.md"]})
	apply(t, dir, "renamed", map[string]*string{"a.bin": nil, "b.md": new("line a\nline b\nline c\nline d\nline e\nline f\n" + withID + "\n")})
	code, out, errb = steppedPush(t, dir, "", "public-text")
	if code != 1 || !strings.Contains(errb, "b.md, line 7: a milestone id") {
		t.Errorf("renamed: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// The names list reads a text file that takes a binary one's place as text, where a short name counts wherever it
// stands.
//
// What it costs when this fails: a short name goes out in prose, not counted by the rule of a binary file.
func TestAShortNameInTextAtABinaryOnesPathCounts(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"a.md": new(compiled("x"))})
	apply(t, dir, "text", map[string]*string{"a.md": new("\x01zkq\x02\n")})
	code, out, errb := stepped(t, dir, []string{"names"}, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+strings.Repeat("0", 40), "NAMES_FILE="+privateList(t, "zkq"))
	if code != 1 || !strings.Contains(errb, "a.md, line 1: a name on the private list") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A text file that takes a binary one's place goes into the patch, whose cap holds for it as for any text file.
//
// What it costs when this fails: a text file past the cap goes out unread.
func TestAHugeTextAtABinaryOnesPathIsRefused(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, map[string]*string{"a.md": new(compiled("x"))})
	apply(t, dir, "text", map[string]*string{"a.md": new(longFiller(6 << 20))})
	code, out, errb := steppedPush(t, dir, "", "public-text")
	if code != 2 || !strings.Contains(errb, "the range's diff cannot be read") {
		t.Errorf("exit %d\nout %.600s\nerr %.600s", code, out, errb)
	}
}

// A milestone id passes in a compiled file: added, taking a text file's place, in a commit a later one takes away,
// in a root commit of a first push, and at a path that holds a space.
//
// What it costs when this fails: a compiled file that holds such bytes cannot be pushed, where the check on the
// pull request passes it.
func TestAMilestoneIDPassesInACompiledFile(t *testing.T) {
	t.Parallel()
	passes := func(row string, code int, out, errb string) {
		t.Helper()
		if code != 0 || !strings.Contains(out, "public-text ok") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", row, code, out, errb)
		}
	}
	for _, path := range []string{"a.bin", "x y.bin"} {
		dir, _ := based(t, nil)
		apply(t, dir, "add", map[string]*string{path: new(compiled(withID))})
		code, out, errb := steppedPush(t, dir, "", "public-text")
		passes(path+" in the net diff", code, out, errb)

		apply(t, dir, "gone", map[string]*string{path: nil})
		code, out, errb = steppedPush(t, dir, "", "public-text")
		passes(path+" in a commit a later one takes away", code, out, errb)

		root, refs := unpushed(t, map[string]*string{path: new(compiled(withID))})
		code, out, errb = stepped(t, root, []string{"public-text"}, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
		passes(path+" in a root commit of a first push", code, out, errb)
	}
	dir, _ := based(t, map[string]*string{"a.md": new("x\n")})
	apply(t, dir, "compiled", map[string]*string{"a.md": new(compiled(withID))})
	code, out, errb := steppedPush(t, dir, "", "public-text")
	passes("a text file that becomes a compiled one", code, out, errb)
}

// A file whose path holds U+FFFD is never counted as binary, so a milestone id in a compiled one is a hit.
//
// What it costs when this fails: a file passes here that the check on the pull request refuses.
func TestACompiledFileAtAReplacementRunesPathIsReadAsText(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	apply(t, dir, "add", map[string]*string{"a\uFFFD.bin": new(compiled(withID))})
	code, out, errb := steppedPush(t, dir, "", "public-text")
	if code != 1 || !strings.Contains(errb, "a\uFFFD.bin, line 2: a milestone id") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A milestone id in a text file is a hit in that commit, though a later commit makes the file a compiled one that
// holds the same line.
//
// What it costs when this fails: an id is published in prose and hidden by the next commit.
func TestAnIDInATextFileThatBecomesCompiledIsAHit(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	bad := apply(t, dir, "text", map[string]*string{"a.md": new(withID + "\n")})
	apply(t, dir, "compiled", map[string]*string{"a.md": new(compiled(withID))})
	code, out, errb := steppedPush(t, dir, "", "public-text")
	refused(t, "public-text", bad, code, out+errb, "a.md, line 1: a milestone id")
}

// A line a parent holds in a binary file is not held for a merge's text file, whatever an attributes file says of
// the binary one.
//
// What it costs when this fails: a merge writes into prose a line that only a compiled file may hold.
func TestABinaryParentsLineStandsInForNoTextLine(t *testing.T) {
	t.Parallel()
	for _, attrs := range []string{"", ".gitattributes", ".git/info/attributes"} {
		dir, _ := based(t, map[string]*string{"g.txt": new("a\n")})
		apply(t, dir, "ours", map[string]*string{"g.txt": new("b\n")})
		git(t, dir, "switch", "-q", "main")
		sha := apply(t, dir, "theirs", map[string]*string{"h.bin": new(compiled(withID))})
		git(t, dir, "update-ref", "refs/remotes/origin/main", sha)
		git(t, dir, "switch", "-q", "topic")
		git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "main")
		merge := apply(t, dir, "merge", map[string]*string{"g.txt": new("b\n" + withID + "\n")})
		apply(t, dir, "gone", map[string]*string{"g.txt": new("b\n")})
		if attrs != "" {
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(attrs)), []byte("*.bin diff\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		code, out, errb := steppedPush(t, dir, "", "public-text")
		refused(t, "public-text", merge, code, out+errb, "g.txt, line 2: a milestone id")
	}
}

// A parent's text file holds its lines though an attributes file calls it binary.
//
// What it costs when this fails: a branch that merged its base cannot be pushed.
func TestAnAttributesFileHidesNoParentsTextLine(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	parent := apply(t, dir, "theirs", map[string]*string{"f.txt": new("kept\n")})
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("*.txt binary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _, _ := stepRunner(t, dir, nil)
	if held, err := r.held([]string{parent}, "kept"); err != nil || !held {
		t.Errorf("held %v, %v; want true", held, err)
	}
}

// A blob is binary by a NUL among its first 8000 bytes, of any size, and one that cannot be read is text.
//
// What it costs when this fails: a file is told apart by another rule than git's, or one that was not read counts
// as binary and is read by no patch.
func TestABlobIsBinaryByItsFirstBytes(t *testing.T) {
	t.Parallel()
	dir, _ := based(t, nil)
	r, _, _ := stepRunner(t, dir, nil)
	objects, err := r.contentTop()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		row, content string
		want         bool
	}{
		{"a NUL in byte 8000", strings.Repeat("a", 7999) + "\x00", true},
		{"a first NUL in byte 8001", strings.Repeat("a", 8000) + "\x00", false},
		{"past what BlobTo reads", binaryOf(1, 65<<20, 0, ""), true},
	} {
		p := filepath.Join(t.TempDir(), "blob")
		if err := os.WriteFile(p, []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := r.binaryBlob(objects, git(t, dir, "hash-object", "-w", "--no-filters", p)); got != c.want {
			t.Errorf("%s: binary %v, want %v", c.row, got, c.want)
		}
	}
	if r.binaryBlob(objects, strings.Repeat("1", 40)) {
		t.Error("a blob that cannot be read must count as text")
	}
}
