package leak

import (
	"strings"
	"testing"
)

// short is a made-up name under countedLength, and long one over it.
const (
	short = "qzx"
	long  = "qzxvkw"
)

// binaryRow runs leak over a push that adds one binary file, with name on the list.
func binaryRow(t *testing.T, name, content string) (code int, out, errb string) {
	t.Helper()
	dir, refs := exemptRepo(t, nil, map[string]string{"art/logo.bin": content})
	return leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, name))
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
			code, out, errb := binaryRow(t, c.name, c.content)
			if code != 1 || !strings.Contains(out, "names refused") || !strings.Contains(errb, "art/logo.bin, piece 1 of 1: 1 hits") {
				t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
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
	code, out, errb := binaryRow(t, short, chance)
	if code != 0 || !strings.Contains(out, "not counted: art/logo.bin: 2") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, short) {
		t.Errorf("the run printed the name:\n%s%s", out, errb)
	}
	code, out, errb = binaryRow(t, short, chance+"written by "+short+" here\x04")
	if code != 1 || !strings.Contains(errb, "art/logo.bin, piece 1 of 1: 1 hits") || !strings.Contains(errb, "not counted: art/logo.bin: 2") {
		t.Errorf("a name in text beside two that are not: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A root commit's binary files are read as every other binary is.
//
// What it costs when this fails: a branch with its own root is refused for bytes that came by chance, or carries a
// name of a text chunk out.
func TestARootCommitsBinaryIsReadAsAnyOther(t *testing.T) {
	t.Parallel()
	for row, c := range map[string]struct {
		content, want string
		code          int
	}{
		"between two bytes": {"\x00\x01" + short + "\xff", "not counted: art/logo.bin: 1", 0},
		"in a text chunk":   {"\x00\x00\x00\x01tEXtAuthor\x00" + short + "\xff", "art/logo.bin, piece 1 of 1: 1 hits", 1},
	} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()
			dir, _ := based(t, nil)
			git(t, dir, "switch", "-q", "--orphan", "other")
			apply(t, dir, "root", map[string]*string{"art/logo.bin": new(c.content)})
			// The file is gone at the head, so the root commit's own read is the only one that meets it.
			apply(t, dir, "remove", map[string]*string{"art/logo.bin": nil})
			git(t, dir, "switch", "-q", "topic")
			git(t, dir, "merge", "-q", "--allow-unrelated-histories", "-m", "merge", "other")
			code, out, errb := stepped(t, dir, []string{"names"},
				RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+strings.Repeat("0", 40), "NAMES_FILE="+privateList(t, short))
			if code != c.code || !strings.Contains(out+errb, c.want) {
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
