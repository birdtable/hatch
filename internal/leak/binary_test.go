package leak

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// binaryOf is a binary file of size bytes: a NUL first, so git judges it binary, then lines of filler, distinct per
// seed so no two files share a blob. When at is positive, needle is written at that offset.
func binaryOf(seed, size, at int, needle string) string {
	var b strings.Builder
	b.Grow(size + 64)
	b.WriteString("\x00BIN")
	line := fmt.Sprintf("%08d-filler-line-of-a-wasm-module-0123456789abcdef\n", seed)
	for b.Len() < size {
		b.WriteString(line)
	}
	s := b.String()[:size]
	if at > 0 {
		s = s[:at] + needle + s[at+len(needle):]
	}
	return s
}

// A name inside an added binary past 1 MiB is found and named by path, though the binary is past the 4 MiB cap of a
// patch.
//
// What it costs when this fails: a binary pushed to a public library carries a private name out unread, or its size
// refuses the whole push.
func TestANameInAnAddedBinaryIsFound(t *testing.T) {
	t.Parallel()
	dir, refs := exemptRepo(t, nil, map[string]string{"plugins/a/plugin.wasm": binaryOf(1, 5<<20, 1<<20+512<<10, private)})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(out, "names refused") || !strings.Contains(errb, "plugins/a/plugin.wasm") {
		t.Errorf("a name in an added binary must be found by path: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, private) {
		t.Errorf("the run printed the name:\n%s%s", out, errb)
	}
}

// The same in a changed binary: a blob modified over the base's.
//
// What it costs when this fails: a push that changes a binary past the cap is refused, or the name goes out unread.
func TestANameInAChangedBinaryIsFound(t *testing.T) {
	t.Parallel()
	base := map[string]string{"plugins/a/plugin.wasm": binaryOf(1, 5<<20, 0, "")}
	dir, refs := exemptRepo(t, base, map[string]string{"plugins/a/plugin.wasm": binaryOf(2, 5<<20, 2<<20, private)})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(out, "names refused") || !strings.Contains(errb, "plugins/a/plugin.wasm") {
		t.Errorf("a name in a changed binary must be found by path: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A hit of patterns.json inside a binary is found.
//
// What it costs when this fails: a decision id or a home path in a binary goes out unread.
func TestAPatternInABinaryIsFound(t *testing.T) {
	t.Parallel()
	dir, refs := exemptRepo(t, nil, map[string]string{"plugins/a/plugin.wasm": binaryOf(1, 5<<20, 3<<20, " see "+decision+" ")})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "plugins/a/plugin.wasm") || !strings.Contains(errb, "a decision id") {
		t.Errorf("a pattern in a binary must be found by path: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// Seven clean binaries, one of them past the 4 MiB cap of a patch by itself, pass with no exemption, and a text diff
// past that cap is still refused. The one past it alone is what a read in batches cannot split.
//
// What it costs when this fails: a push of a few large binaries is refused whole, or a text diff past the cap passes
// unread.
func TestCleanBinariesPastTheCapPassAndAHugeTextStillRefuses(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := range 7 {
		size := patchCap / 6
		if i == 0 {
			size = patchCap + 64<<10
		}
		files[fmt.Sprintf("plugins/p%d/plugin.wasm", i)] = binaryOf(i+1, size, 0, "")
	}
	dir, refs := exemptRepo(t, nil, files)
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if !strings.Contains(out, "names ok") || !strings.Contains(out, "public-text ok") {
		t.Errorf("seven clean binaries must pass: exit %d\nout %s\nerr %s", code, out, errb)
	}

	text := strings.Repeat("a clean line of text\n", 5<<20/21)
	dir, refs = exemptRepo(t, nil, map[string]string{"big.txt": text})
	code, _, errb = leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code == 0 || !strings.Contains(errb, "the range's diff cannot be read") {
		t.Errorf("a text diff past the cap must still be refused: exit %d\nerr %s", code, errb)
	}
}

// A binary the exemptions name at its blob is left out, as before, whatever it holds.
//
// What it costs when this fails: an exemption for a reviewed binary stops working, or stops being named.
func TestAnExemptedBinaryIsLeftOut(t *testing.T) {
	t.Parallel()
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	reviewed := binaryOf(1, 5<<20, 2<<20, private)
	id := blobID(t, probe, reviewed)
	base := map[string]string{exemptFile: id + " plugins/a/plugin.wasm\n"}
	dir, refs := exemptRepo(t, base, map[string]string{"plugins/a/plugin.wasm": reviewed})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if !strings.Contains(out, "names ok") || !strings.Contains(out, "plugins/a/plugin.wasm at blob "+id) {
		t.Errorf("an exempted binary must be left out and named: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A binary a push adds that is one byte past binaryCap is exit 2: refused by its path and size, never read, and
// neither the names step nor the public-text step reports it clean.
//
// What it costs when this fails: a binary too large to read passes unread, or the cap is raised past what one read
// of a blob may take.
func TestABinaryPastTheReadCapIsExitTwo(t *testing.T) {
	t.Parallel()
	big := binaryOf(1, binaryCap+1, 0, "")
	dir, refs := exemptRepo(t, nil, map[string]string{"plugins/a/plugin.wasm": big})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 2 || !strings.Contains(errb, "plugins/a/plugin.wasm: its blob is "+strconv.Itoa(len(big))+" bytes, past the 60 MiB") {
		t.Errorf("a binary past the cap must be exit 2 by path and size: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out, "names ok") || strings.Contains(out, "public-text ok") {
		t.Errorf("a binary past the cap passed unread:\n%s", out)
	}
}

// A binary the object store holds other bytes under is a hit by its place: hatch hashes what it reads,
// and BlobTo's own refusal of those bytes does not take that finding's place.
//
// What it costs when this fails: a store that answers an id with other bytes passes a binary nobody read.
func TestABinaryTheStoreHoldsOtherBytesUnderIsRefused(t *testing.T) {
	t.Parallel()
	id := probeID(t, "\x00bytes\n")
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": "\x00bytes\n"})
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	if _, err := w.Write([]byte("blob 7\x00\x00other\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	obj := filepath.Join(dir, ".git", "objects", id[:2], id[2:])
	if err := os.Chmod(obj, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(obj, z.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "p.wasm: read as another blob than the file's") {
		t.Errorf("a binary read as another blob must be refused by its place: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A binary whose path holds a name on the private list, and whose bytes hold one too, is named by its number among
// the range's paths, and the path prints on neither stdout nor stderr.
//
// What it costs when this fails: the names step publishes a private name that it refuses.
func TestABinaryWhosePathHoldsANameIsNamedByItsPlace(t *testing.T) {
	t.Parallel()
	path := "tools/" + private + ".wasm"
	dir, refs := exemptRepo(t, nil, map[string]string{path: binaryOf(1, 5<<20, 2<<20, private)})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "file 1 of the range's paths, piece") {
		t.Errorf("a binary whose path is a hit must be named by its number: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, private) {
		t.Errorf("the path printed:\nout %s\nerr %s", out, errb)
	}
}
