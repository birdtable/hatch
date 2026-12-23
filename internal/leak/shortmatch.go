package leak

import (
	"strings"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// In a binary file a match of the names list counts when chance does not make it: countedLength characters or
// more wherever it stands, and a shorter one only in a run of text of leastRun characters. A run that long around
// a name of 3 characters comes by chance less than once in 1,000 MB of random bytes.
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

// inText says whether the match at piece[from:to], of n characters, stands in a run of leastRun characters. One NUL
// between two characters of a run joins them and is not counted. Each side is read only as far as the length needs,
// so a long line full of matches is not walked once for each. A run that reaches an end of the piece where the
// file goes on cannot be read whole, and the match counts.
func inText(piece string, from, to, n int, at pieceAt) bool {
	left, atStart := runBeside(piece, from-1, -1)
	right, atEnd := runBeside(piece, to, 1)
	return atStart && at.before || atEnd && at.after || n+left+right >= leastRun
}

// runBeside counts the characters of a run from piece[i] on, step -1 reading back and 1 forward, and says whether
// the run reached the end of the piece. It stops at leastRun.
func runBeside(piece string, i, step int) (n int, end bool) {
	for ; i >= 0 && i < len(piece); i += step {
		if n >= leastRun {
			return n, false
		}
		switch next := i + step; {
		case inRun(piece[i]):
			n++
		case piece[i] != 0 || next >= 0 && next < len(piece) && !inRun(piece[next]):
			return n, false
		}
	}
	return n, true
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
	return "; short matches in no run of text, not counted: " + strings.Join(r.short, ", ")
}
