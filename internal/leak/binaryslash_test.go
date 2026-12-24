package leak

import (
	"strings"
	"testing"
)

// A line of a binary file that holds a backslash before a slash is read once more with the backslashes taken away,
// and counted by the rule of a binary file.
//
// What it costs when this fails: a listed name with a slash goes out in a binary file, written with backslashes.
func TestAListedNameOfABinaryIsFoundWithBackslashesBeforeItsSlash(t *testing.T) {
	t.Parallel()
	const long, brief = "quill/zork", "q/z"
	names, err := parseNames(long + "\n" + brief + "\n")
	if err != nil {
		t.Fatal(err)
	}
	fill := func(n int) string { return strings.Repeat("\x01", n) }
	for row, c := range map[string]struct {
		content     string
		hits, short int
	}{
		"one backslash":                  {"\x00" + `quill\/zork`, 1, 0},
		"three backslashes":              {"\x00" + `quill\\\/zork`, 1, 0},
		"the backslash before a letter":  {"\x00" + `quil\l/zork`, 0, 0},
		"both readings give it, once":    {"\x00" + `quill/zork a\/b`, 1, 0},
		"the second reading gives more":  {"\x00" + `quill/zork quill\/zork`, 2, 0},
		"a line with no newline, long":   {fill(pieceSize+100) + `quill\/zork` + fill(100), 1, 0},
		"across the end of a piece":      {fill(pieceSize-5) + `quill\/zork` + fill(100), 1, 0},
		"short, in a run of text":        {"\x00\x01" + `{"path":"q\/z","n":1}` + "\x01", 1, 0},
		"short, filling a field":         {"\x01\x00\x00" + `q\/z` + "\x00\x00\x01", 1, 0},
		"short, between two other bytes": {"\x00\x01" + `q\/z` + "\x01", 0, 1},
		"short, the run is backslashes":  {"\x00\x01" + `q\\\\\\\\\\/z` + "\x01", 0, 1},
		// Two lines of one piece, each read a second time: nothing of the first is left for the second.
		"two lines, the name in the first":  {"\x00" + `quill\/zork` + "\n" + `a\/b`, 1, 0},
		"two lines, the name in the second": {"\x00" + `a\/b` + "\n" + `quill\/zork`, 1, 0},
	} {
		m, err := newMatcher(names, true)
		if err != nil {
			t.Fatal(err)
		}
		m.binary = true
		rd, err := readPieces(t.Context(), strings.NewReader(c.content), int64(len(c.content)), 40, []*matcher{m})
		if err != nil {
			t.Fatal(err)
		}
		hits := 0
		for _, h := range rd.hits {
			hits += h.count
		}
		if hits != c.hits || m.short != c.short {
			t.Errorf("%s: %d hits and %d not counted, want %d and %d", row, hits, m.short, c.hits, c.short)
		}
	}
}
