package leak

import (
	"fmt"
	"strings"
	"testing"
)

// short is a made-up name under countedLength, and long one over it.
const (
	short = "qzx"
	long  = "qzxvkw"
)

// binaryRun is what the names step says of a push of one commit that adds one binary file.
type binaryRun struct {
	code      int
	out, errb string
	commit    string // "commit <sha>, ", as each place starts
}

// binaryRow runs the names step over a push that adds content at path, with entry on the list. The step alone: the
// steps before it read the content by other rules.
func binaryRow(t *testing.T, entry, path, content string) binaryRun {
	t.Helper()
	dir, refs := exemptRepo(t, nil, map[string]string{path: content})
	head, _, _ := strings.Cut(refs, ":")
	code, out, errb := stepped(t, dir, []string{"names"}, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, entry))
	return binaryRun{code, out, errb, "commit " + head + ", "}
}

// In a binary file a name of the list is found when it is long, or when it stands in a run of text.
//
// What it costs when this fails: a push of a picture or a bundle carries a private name out.
func TestANameOfABinaryThatChanceDoesNotMakeIsFound(t *testing.T) {
	t.Parallel()
	for row, c := range map[string]struct{ name, content string }{
		"the author of a PNG text chunk": {short, "\x89PNG\x1a\x00\x00\x00\x01tEXtAuthor\x00" + short + "\x9c\x01"},
		"a source path in a wasm file":   {short, "\x00asm\x01\x00\x00\x00\xff/Us" + "ers/" + short + "/src/main.go\x00\xff"},
		"a long name between two bytes":  {long, "\x00\x01" + long + "\xff\x02"},
		"a line of a text with a NUL":    {short, "a first line\x00\nan ordinary line\n" + short + "\nand one more\n"},
	} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			got := binaryRow(t, c.name, "art/logo.bin", c.content)
			if got.code != 1 || !strings.Contains(got.out, "names refused") ||
				!strings.Contains(got.errb, got.commit+"art/logo.bin, piece 1 of 1: 1 hits") {
				t.Errorf("exit %d\nout %s\nerr %s", got.code, got.out, got.errb)
			}
		})
	}
}

// A short name between bytes that are no text passes, and the run says which file and how many. A name that counts
// in the same file is still refused.
//
// What it costs when this fails: a new picture is refused for bytes that came by chance, or a match is dropped with
// nothing said.
func TestAShortNameInNoRunOfTextIsSaidAndNotCounted(t *testing.T) {
	t.Parallel()
	chance := "\x00\x01" + short + "\xff\x02" + short + "\x03"
	got := binaryRow(t, short, "art/logo.bin", chance)
	if got.code != 0 || !strings.Contains(got.out, "not counted: "+got.commit+"art/logo.bin: 2\n") {
		t.Errorf("exit %d\nout %s\nerr %s", got.code, got.out, got.errb)
	}
	if strings.Contains(got.out+got.errb, short) {
		t.Errorf("the run printed the name:\n%s%s", got.out, got.errb)
	}
	got = binaryRow(t, short, "art/logo.bin", chance+"written by "+short+" here\x04")
	if got.code != 1 || !strings.Contains(got.errb, got.commit+"art/logo.bin, piece 1 of 1: 1 hits") ||
		!strings.Contains(got.errb, "not counted: "+got.commit+"art/logo.bin: 2:\n") {
		t.Errorf("a name in text beside two that are not: exit %d\nout %s\nerr %s", got.code, got.out, got.errb)
	}
}

// Where the rule turns, each count exact: the length of a name and of a run, the NUL that joins a run, the places
// after bytes that are more than one to a character or no character at all, an entry with a boundary, and a match
// that two pieces both hold.
//
// What it costs when this fails: a name is dropped, or a match of chance refuses a push, one character from where
// the rule says.
func TestAShortNameOfABinaryIsCountedByItsRun(t *testing.T) {
	t.Parallel()
	const bounded = `\b` + short + `\b`
	// The bytes before the name on its line are many more than its characters, by more than a run is long.
	before := "\x00\xff\xfe" + strings.Repeat("é", 20) + "\x01"
	inTextRow := "written by " + short + " here"
	bare := "\x01\xff é\x01" + short + "\x02"
	// A name whole in the bytes that both pieces of a file with no newline hold.
	overlap := "\x00" + strings.Repeat("\x01", pieceSize-101) + short + strings.Repeat("\x01", 200)
	for row, c := range map[string]struct {
		entry, content      string
		hits, short, pieces int
	}{
		"4 characters":                  {"qzxv", "\x00\x01qzxv\xff\x02", 0, 1, 1},
		"5 characters":                  {"qzxvk", "\x00\x01qzxvk\xff\x02", 1, 0, 1},
		"a run of 11":                   {short, "\x00\x01written " + short + "\x01", 0, 1, 1},
		"a run of 12":                   {short, "\x00\x01written: " + short + "\x01", 1, 0, 1},
		"one NUL, both sides needed":    {short, "\x00\x01name:\x00" + short + " src\x01", 1, 0, 1},
		"two NULs":                      {short, "\x00\x01name:\x00\x00" + short + " src\x01", 0, 1, 1},
		"after other bytes, text first": {short, before + inTextRow + bare, 1, 1, 1},
		"after other bytes, text last":  {short, before + short + "\x02\xff é\x01" + inTextRow + "\x01", 1, 1, 1},
		"a boundary, between two bytes": {bounded, "\x00\x01" + short + "\xff\x02", 0, 1, 1},
		"a boundary, in text":           {bounded, "\x00\x01" + inTextRow + "\x01", 1, 0, 1},
		"in the overlap of two pieces":  {short, overlap, 0, 1, 2},
	} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			got := binaryRow(t, c.entry, "art/logo.bin", c.content)
			place := got.commit + "art/logo.bin"
			wantCode, end := 0, "\n"
			if c.hits > 0 {
				wantCode, end = 1, ":\n"
				if want := fmt.Sprintf("%s, piece 1 of %d: %d hits", place, c.pieces, c.hits); !strings.Contains(got.errb, want) {
					t.Errorf("no %q", want)
				}
			}
			want := fmt.Sprintf("not counted: %s: %d%s", place, c.short, end)
			if c.short == 0 {
				want = ""
			}
			all := got.out + got.errb
			if got.code != wantCode || !strings.Contains(all, want) || (c.short == 0) == strings.Contains(all, "not counted") {
				t.Errorf("exit %d\nout %s\nerr %s", got.code, got.out, got.errb)
			}
		})
	}
}

// A binary file whose path is itself a hit is named by its number where its short matches are said too.
//
// What it costs when this fails: the line that says what was not counted prints a name of the list.
func TestAShortNameNotCountedNeverPrintsAPathThatIsAHit(t *testing.T) {
	t.Parallel()
	got := binaryRow(t, short, "art/"+short+".bin", "\x00\x01"+short+"\xff\x02")
	want := "not counted: " + got.commit + "file 1 of the range's paths: 1:\n"
	if got.code != 1 || !strings.Contains(got.errb, want) {
		t.Errorf("exit %d\nout %s\nerr %s", got.code, got.out, got.errb)
	}
	if strings.Contains(got.out+got.errb, short) {
		t.Errorf("the run printed the name:\n%s%s", got.out, got.errb)
	}
}

// A root commit's binary files are read as every other binary is.
//
// What it costs when this fails: a branch with its own root is refused for bytes that came by chance, or carries a
// name of a text chunk out.
func TestARootCommitsBinaryIsReadAsAnyOther(t *testing.T) {
	t.Parallel()
	// Each wanted text is around the root commit's id.
	for row, c := range map[string]struct {
		content, lead, tail string
		code                int
	}{
		"between two bytes": {"\x00\x01" + short + "\xff", "not counted: commit ", ", art/logo.bin: 1\n", 0},
		"in a text chunk": {
			"\x00\x00\x00\x01tEXtAuthor\x00" + short + "\xff", "commit ", ", art/logo.bin, piece 1 of 1: 1 hits", 1,
		},
	} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			dir, _ := based(t, nil)
			git(t, dir, "switch", "-q", "--orphan", "other")
			root := apply(t, dir, "root", map[string]*string{"art/logo.bin": new(c.content)})
			// The file is gone at the head, so the root commit's own read is the only one that meets it.
			apply(t, dir, "remove", map[string]*string{"art/logo.bin": nil})
			git(t, dir, "switch", "-q", "topic")
			git(t, dir, "merge", "-q", "--allow-unrelated-histories", "-m", "merge", "other")
			code, out, errb := stepped(t, dir, []string{"names"},
				RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+strings.Repeat("0", 40), "NAMES_FILE="+privateList(t, short))
			if code != c.code || !strings.Contains(out+errb, c.lead+root+c.tail) {
				t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
			}
		})
	}
}

// A match whose run of text a cut of the read breaks counts.
//
// What it costs when this fails: a name in text goes out because each piece held half of its run.
func TestAShortNameAtACutOfTheReadCounts(t *testing.T) {
	t.Parallel()
	names, err := parseNames(short)
	if err != nil {
		t.Fatal(err)
	}
	fill := func(n int) string { return strings.Repeat("\x01", n) }
	for row, content := range map[string]string{
		"the run before it is in the piece before": fill(100) + "written by\n" + short + fill(pieceSize),
		"the run after it is in the next piece":    fill(100) + short + "\nwrote this file" + fill(pieceSize),
	} {
		m, err := newMatcher(names, true)
		if err != nil {
			t.Fatal(err)
		}
		m.binary = true
		rd, err := readPieces(t.Context(), strings.NewReader(content), int64(len(content)), 40, []*matcher{m})
		if err != nil {
			t.Fatal(err)
		}
		if len(rd.hits) != 1 || m.short != 0 {
			t.Errorf("%s: %d hits and %d not counted, want 1 and 0", row, len(rd.hits), m.short)
		}
	}
}
