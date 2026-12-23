package leak

import (
	"strings"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// In a binary file a match of the names list counts when it is countedLength characters or more, wherever it
// stands. A shorter one counts in a run of text of leastRun characters, after a marker in its run, or where it
// fills a field. A run that long around a name of 3 characters comes by chance less than once in 1,000 MB of
// random bytes.
const (
	countedLength = 5
	leastRun      = 12
)

// inRun says whether b, beside a match, is part of its run of text: printable ASCII, a tab or a line end. The
// match's own characters belong to the run whatever they are.
func inRun(b byte) bool {
	return b >= 0x20 && b <= 0x7e || b == '\t' || b == '\n' || b == '\r'
}

// pieceAt says where a piece stands in its file: whether bytes come before it and after it, and how many of its
// first bytes the piece before it held too.
type pieceAt struct {
	before, after bool
	seen          int
}

// inText says whether the match at piece[from:to], of n characters, counts by what stands around it: a run of
// leastRun characters, a run that holds a marker before the match, or two NULs on each side, where an end of the
// file, or one NUL that is its first or last byte, stands for them. One NUL between two characters of a run joins
// them and is not counted. Each side is read only as far as the length needs, so a long line full of matches is not
// walked once for each. A run that reaches an end of the piece where the file goes on cannot be read whole, and the
// match counts: that is also so for a field that such an end cuts.
func inText(piece string, from, to, n int, at pieceAt) bool {
	left, first := runBeside(piece, from-1, -1)
	right, last := runBeside(piece, to, 1)
	if first < 0 && at.before || last >= len(piece) && at.after || n+left+right >= leastRun {
		return true
	}
	// The run before the match is shorter than leastRun here, so runBeside read all of it.
	run := piece[first+1 : from]
	// The type of a PNG text chunk and the magic of a tar header, each a little before a keyword or a user name.
	return strings.Contains(run, "tEXt") || strings.Contains(run, "ustar") ||
		walled(piece, from-1, -1) && walled(piece, to, 1)
}

// runBeside counts the characters of a run from piece[i] on, step -1 reading back and 1 forward, and returns where
// it stopped: at the first byte past the run, or outside the piece when the run reached its end. It stops at
// leastRun.
func runBeside(piece string, i, step int) (n, stop int) {
	for ; i >= 0 && i < len(piece); i += step {
		if n >= leastRun {
			return n, i
		}
		switch next := i + step; {
		case inRun(piece[i]):
			n++
		case piece[i] != 0 || next >= 0 && next < len(piece) && !inRun(piece[next]):
			return n, i
		}
	}
	return n, i
}

// walled says whether the piece ends at piece[i], or a NUL stands there with a second NUL or the end of the piece
// after it, step -1 reading back and 1 forward. An end of the piece where the file goes on has already made the
// match count.
func walled(piece string, i, step int) bool {
	if i < 0 || i >= len(piece) {
		return true
	}
	next := i + step
	return piece[i] == 0 && (next < 0 || next >= len(piece) || piece[next] == 0)
}

// counted is how many matches of c in the line of a binary file count. The others are added to m.short, one the
// piece before held whole left out.
func (m *matcher) counted(c *class, ls *lineState) (int, error) {
	n := 0
	// The matches come in order, so the byte offset goes on from the last one: the line is walked once.
	runes, offset := 0, 0
	err := c.matches(ls.runesOf(), func(mt *regexp2.Match) error {
		part := ""
		if g := mt.GroupByNumber(c.group); g != nil {
			part = g.String()
		}
		if allowed, err := c.allows(part); allowed || err != nil {
			return err
		}
		if mt.Length >= countedLength {
			n++
			return nil
		}
		offset += byteOffset(ls.line[offset:], mt.Index-runes)
		runes = mt.Index
		to := offset + byteOffset(ls.line[offset:], mt.Length)
		switch {
		case inText(ls.piece, ls.start+offset, ls.start+to, mt.Length, ls.at):
			n++
		case ls.start+to > ls.at.seen:
			m.short++
		}
		return nil
	})
	return n, err
}

// byteOffset is where the rune numbered n of s starts, a byte that is no valid UTF-8 being one rune.
func byteOffset(s string, n int) int {
	i := 0
	for range n {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return i
}

// shortNote names each binary file with matches that were not counted, by its place, with how many, or is "" when
// none was. Never a name and never a byte of the file.
func (r *runner) shortNote() string {
	if len(r.short) == 0 {
		return ""
	}
	return "; short matches in no run of text, beside no marker and in no field of their own, not counted: " + strings.Join(r.short, ", ")
}
