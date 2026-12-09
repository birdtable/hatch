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
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
)

// probeID is the blob id git gives text, in a repository of its own.
func probeID(t *testing.T, text string) string {
	t.Helper()
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	return blobID(t, probe, text)
}

// line is a short line of 37 bytes, as a text blob holds.
const line = "abcdefghijklmnopqrstuvwxyz0123456789\n"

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

// A hit cut by the end of a piece that holds no newline is found whole in the next, which starts with the overlap.
//
// What it costs when this fails: a hit placed across the cut of a line longer than a piece passes, unread in
// either piece.
func TestAHitThatStraddlesTwoPiecesIsFound(t *testing.T) {
	// One line longer than a piece, and the first piece ends three bytes into the decision id.
	text := strings.Repeat(" ", pieceSize-3) + decision + "\n"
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
	big := strings.Repeat(line, 5<<20/37)
	id := probeID(t, big)
	dir, refs := exemptRepo(t, nil, map[string]string{"plugins/p/plugin.wasm": big, exemptFile: id + " plugins/p/plugin.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	// Each piece holds the 28339 whole lines that fit in 1 MiB, so the 141699 lines are 6 pieces.
	want := "plugins/p/plugin.wasm at blob " + id + " read in 6 pieces"
	if !strings.Contains(lineOf(out, "exempt ok"), want) {
		t.Errorf("want %q:\nexit %d\nout %s\nerr %s", want, code, out, errb)
	}
	for _, step := range []string{"public-text", "names"} {
		if !strings.Contains(lineOf(out, step+" ok"), "entry 1 of the pushed "+exemptFile+" at blob "+id+", read clean in this push") {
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

// A pushed entry reads clean where the repository's configuration names git-lfs's filter, as on GitHub's macOS
// runners: the read is the raw blob, and no filter runs.
//
// What it costs when this fails: every push of an entry, by anyone with git-lfs installed, is exit 2.
func TestAPushedEntryReadsCleanUnderAGitLFSFilter(t *testing.T) {
	id := probeID(t, "bytes\n")
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": "bytes\n", ".gitattributes": "p.wasm filter=lfs\n", exemptFile: id + " p.wasm\n"})
	// hatch leak runs git with no account's or system's configuration, so the repository's own is where a
	// filter it would meet is set.
	git(t, dir, "config", "filter.lfs.smudge", "false")
	git(t, dir, "config", "filter.lfs.process", "false")
	git(t, dir, "config", "filter.lfs.required", "true")
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if !strings.Contains(lineOf(out, "exempt ok"), "p.wasm at blob "+id+" read in 1 pieces") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A pushed entry whose blob is past 16 MiB is exit 2, never read, and exempts nothing.
//
// What it costs when this fails: one read holds a blob of any size, or a blob too large to read passes unread.
func TestAPushedBlobPastSixteenMiBIsExitTwo(t *testing.T) {
	big := strings.Repeat(line, blobCap/37+1)
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": big, exemptFile: probeID(t, big) + " p.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 2 || !strings.Contains(errb, "p.wasm: its blob is "+strconv.Itoa(len(big))+" bytes, past the 16 MiB") || strings.Contains(out, "read clean in this push") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A blob the object store holds other bytes under is refused: hatch hashes what it reads, since BlobTo does not.
//
// What it costs when this fails: a store that answers an id with other bytes exempts a file nobody read.
func TestABlobTheStoreHoldsOtherBytesUnderIsRefused(t *testing.T) {
	id := probeID(t, "bytes\n")
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": "bytes\n", exemptFile: id + " p.wasm\n"})
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	if _, err := w.Write([]byte("blob 6\x00other\n")); err != nil {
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
	if code != 1 || !strings.Contains(errb, "p.wasm: read as another blob than its entry names") || strings.Contains(out, "read clean in this push") {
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

// A piece starts at a line start: a line that crosses the 1 MiB edge is read whole in the next piece, never from
// inside it, so a piece makes no line start a pattern anchors to.
//
// What it costs when this fails: a clean blob whose bytes fall a certain way across an edge is refused for a hit
// it does not hold, and its entry cannot land.
func TestALineAcrossAPieceEdgeIsReadWhole(t *testing.T) {
	// 28229 lines of 37 bytes and "lic : " put the B of BSD-3-Clause at byte 1044479, one byte before where a
	// piece repeating the last 4 KiB of the one before would start.
	text := strings.Repeat(line, 28229) + "lic : BSD-3-Clause\n" + strings.Repeat(line, 200)
	if i := strings.Index(text, "BSD-3"); i != 1044479 {
		t.Fatalf("the B is at byte %d", i)
	}
	id := probeID(t, text)
	dir, refs := exemptRepo(t, nil, map[string]string{"p.wasm": text, exemptFile: id + " p.wasm\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if !strings.Contains(lineOf(out, "exempt ok"), "p.wasm at blob "+id+" read in 2 pieces") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// An entry the push adds whose path holds a name on the private list, and no pattern hit, is named by its number in
// the pushed list in every step's note, and its path prints on neither stdout nor stderr.
//
// What it costs when this fails: public-text's note publishes a private name that names refuses.
func TestAPushedEntryWhosePathHoldsANameIsNamedByItsPlace(t *testing.T) {
	path := "tools/" + private + ".wasm"
	id := probeID(t, "bytes\n")
	dir, refs := exemptRepo(t, nil, map[string]string{path: "bytes\n", exemptFile: id + " " + path + "\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if !strings.Contains(lineOf(out, "public-text ok"), "entry 1 of the pushed "+exemptFile+" at blob "+id+", read clean in this push") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, private) {
		t.Errorf("the path printed:\nout %s\nerr %s", out, errb)
	}
}

// The exempt step's time on a 16 MiB blob of short lines, against patterns.json and a names list of 1,000 lines.
// It runs in CI alone, prints its figure, and is no gate: the pull request states each system's figure against the
// timeExempt times the exempt step on n entries of size bytes each, read against patterns.json and 1,000 names, and
// prints the figure. It gates nothing: CI runs it alone, without -race, on each system.
func timeExempt(t *testing.T, label string, n, size int) {
	t.Helper()
	if os.Getenv("CI") == "" {
		t.Skip("CI alone times this")
	}
	files := map[string]string{}
	var entries strings.Builder
	for k := range n {
		// Lines of a build's text, one in ten with an address the allow list lets through, each blob its own.
		var b strings.Builder
		fmt.Fprintf(&b, "blob %d\n", k)
		for b.Len() < size {
			fmt.Fprintf(&b, "%s", line)
			if b.Len()%10 == 0 {
				b.WriteString("contact: someone@example.com for /home/someone/x\n")
			}
		}
		name := fmt.Sprintf("p%d.wasm", k)
		files[name] = b.String()
		fmt.Fprintf(&entries, "%s %s\n", probeID(t, files[name]), name)
	}
	files[exemptFile] = entries.String()
	dir, refs := exemptRepo(t, nil, files)
	var names strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&names, "synthname%04dq\n", i)
	}
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte(names.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := gitrun.Open(time.Minute, gitrun.MaxListing)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb strings.Builder
	r := &runner{ctx: t.Context(), git: g, top: dir, stdout: &out, stderr: &errb, timeout: 10 * time.Minute, baseRef: "refs/remotes/origin/main"}
	spans, head, err := r.spans(refs+":"+topic, r.baseRef, false)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	code, note := r.exemptRead(spans, head, list)
	took := time.Since(start)
	if code != exitOK {
		t.Fatalf("exit %d: %s\nerr %s", code, note, errb.String())
	}
	fmt.Printf("hatch exempt timing: %s, 1,000 names: %.2f s\n", label, took.Seconds())
}

func TestTheExemptStepTimeOnSixteenMiB(t *testing.T) {
	timeExempt(t, "1 blob of 16 MiB", 1, blobCap-1<<20)
}

func TestTheExemptStepTimeOnOneBlobOf6Dot5MB(t *testing.T) {
	timeExempt(t, "1 blob of 6.5 MB", 1, 6_500_000)
}

func TestTheExemptStepTimeOnEighteenBlobsOf6Dot5MB(t *testing.T) {
	timeExempt(t, "18 blobs of 6.5 MB", 18, 6_500_000)
}
