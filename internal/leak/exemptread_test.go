package leak

import (
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// probeID is the blob id git gives text, in a repository of its own.
func probeID(t *testing.T, text string) string {
	t.Helper()
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	return blobID(t, probe, text)
}

// piecesFor is how many pieces a blob of size bytes is read in.
func piecesFor(size int) int {
	if size <= pieceSize {
		return 1
	}
	step := pieceSize - pieceOverlap
	return 1 + (size-pieceSize+step-1)/step
}

// A pushed entry whose blob holds a pattern hit is refused at the first step, by place, piece and class, and the
// text never prints.
//
// What it costs when this fails: an entry exempts a file holding what public-text refuses.
func TestAPushedEntryWhoseBlobHoldsAPatternHitIsRefused(t *testing.T) {
	text := "fine\nsee " + decision + "\n"
	dir, refs := exemptRepo(t, nil, map[string]string{"notes.txt": text, exemptFile: probeID(t, text) + " notes.txt\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(out, "exempt refused") || !strings.Contains(errb, "notes.txt, piece 1 of 1: 1 hits of a decision id") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, decision) {
		t.Errorf("the hit printed its text:\nout %s\nerr %s", out, errb)
	}
}

// A pushed entry whose blob holds a name on the private list is refused, and the name never prints.
//
// What it costs when this fails: an entry exempts a file holding a private name.
func TestAPushedEntryWhoseBlobHoldsANamesHitIsRefused(t *testing.T) {
	text := "bytes\nby " + private + "\n"
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": text, exemptFile: probeID(t, text) + " p.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "p.wasm, piece 1 of 1: 1 hits of a name on the private list") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, private) {
		t.Errorf("the hit printed the name:\nout %s\nerr %s", out, errb)
	}
}

// A hit cut by the end of one piece is found whole in the next, which starts with the overlap.
//
// What it costs when this fails: a hit placed across a cut passes, unread in either piece.
func TestAHitThatStraddlesTwoPiecesIsFound(t *testing.T) {
	// Short lines up to the cut, as the 4 MiB test writes, and the first piece ends three bytes into the decision id.
	fill := strings.Repeat("abcdefghijklmnopqrstuvwxyz0123456789\n", (pieceSize-4)/37)
	fill += strings.Repeat("z", pieceSize-4-len(fill))
	text := fill + "\n" + decision + "\n"
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": text, exemptFile: probeID(t, text) + " p.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "p.wasm, piece 2 of 2: 1 hits of a decision id") || strings.Contains(errb, "piece 1 of 2") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A clean blob past go-gitrun's 4 MiB cap is read in pieces, says how many, and its entry exempts it in the same
// push, in public-text and names.
//
// What it costs when this fails: an entry and its file cannot land in one push, or land with the file unread.
func TestACleanBlobOverFourMiBPassesWithItsPieceCount(t *testing.T) {
	big := strings.Repeat("abcdefghijklmnopqrstuvwxyz0123456789\n", 5<<20/37)
	id := probeID(t, big)
	dir, refs := exemptRepo(t, nil, map[string]string{"plugins/p/plugin.wasm": big, exemptFile: id + " plugins/p/plugin.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	want := "plugins/p/plugin.wasm at blob " + id + " read in " + strconv.Itoa(piecesFor(len(big))) + " pieces"
	if !strings.Contains(lineOf(out, "exempt ok"), want) {
		t.Errorf("want %q:\nexit %d\nout %s\nerr %s", want, code, out, errb)
	}
	for _, step := range []string{"public-text", "names"} {
		if !strings.Contains(lineOf(out, step+" ok"), "plugins/p/plugin.wasm at blob "+id+", read clean in this push") {
			t.Errorf("the read file is left out of %s and named:\nout %s", step, out)
		}
	}
}

// A pushed entry whose blob id is not the pushed file's is refused, and exempts nothing.
//
// What it costs when this fails: an entry read at one blob exempts another.
func TestAPushedEntryWhoseBlobIDDoesNotMatchIsRefused(t *testing.T) {
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": "bytes\n", exemptFile: probeID(t, "other\n") + " p.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "p.wasm: the pushed file is not a regular file at the blob id its entry names") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A file the pushed tree's export-ignore keeps out of the archive is never read, so its entry exempts nothing.
//
// What it costs when this fails: an attribute of the push hides its own file from the read.
func TestAPushedEntryTheArchiveLeavesOutIsRefused(t *testing.T) {
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": "bytes\n", ".gitattributes": "p.wasm export-ignore\n", exemptFile: probeID(t, "bytes\n") + " p.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "p.wasm: not in the pushed tree's archive") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// An entry already on the base ref is not read again.
//
// What it costs when this fails: every push re-reads every landed binary.
func TestAnEntryOnTheBaseRefIsNotReadAgain(t *testing.T) {
	id := probeID(t, "bytes\n")
	dir, refs := exemptRepo(t, map[string]string{exemptFile: id + " p.wasm\n"}, map[string]string{"p.wasm": "bytes\n", "notes.txt": "fine\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if !strings.Contains(out, "exempt ok, no entry") || strings.Contains(out, "read in") || !strings.Contains(out, "names ok") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}
