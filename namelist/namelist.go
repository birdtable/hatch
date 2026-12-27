// Package namelist reads a hashed list of forbidden names and finds them in a text.
//
// A name is never in the clear: not in the list, not in an error, and not in what a value of this package
// prints under any verb of fmt. A find says where a name stands. What to print is the caller's to choose.
//
// Built on: the standard library: crypto/sha256 and encoding/hex for the hashes, regexp for the words of a
// text, and unicode's tables for their case and script.
// Adds: a list of names held by their SHA-256, the lines such a list holds for a name (Lines), and the search
// for a listed name in a text, whatever its letter case and whether its words are apart, run together or
// hyphenated (Find).
// Configured by: the caller. The list's bytes, the text and what to print are its own. The package opens no
// file, runs no command and reads no variable.
package namelist

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxWords is the most words a name of the list holds.
const MaxWords = 4

// maxLetters is the largest letter count a list line may carry.
const maxLetters = 1000

// ErrEmpty is a list that holds no hash. It is an error, since a scan by no name proves nothing.
var ErrEmpty = errors.New("the list holds no hash")

// LineError is a line of the list that Read cannot take. It holds the line's number and nothing of its text,
// since the line may be a name in the clear.
type LineError struct {
	Line int // from 1
}

func (e *LineError) Error() string {
	return fmt.Sprintf("line %d of the list is not a SHA-256 in hex (64 digits), with an optional letter count and a note after it", e.Line)
}

// row is what one list line says past its hash: the letter count, 0 when it
// carries none, and the note, "" when it carries none.
type row struct {
	letters int
	note    string
}

// contents is what a List holds of its list.
type contents struct {
	// rows are the rows that carry each hash.
	rows map[[sha256.Size]byte][]row
	// counts are the letter counts the rows carry, each once, in order.
	counts []int
	// lines is how many lines held a hash.
	lines int
}

// List is a list of names, each by its SHA-256. Make one with Read. It is safe for use by several goroutines
// at once, and it prints as "namelist.List" and no more.
//
// What Find works out about the words of a text it keeps for that call alone, so a List does not grow however
// long it is used.
type List struct {
	// sealed gives what Read made. It is a function and not a pointer, so that nothing that reads this unexported
	// field can follow it: do not make it a pointer. fmt calls no method on a value in another struct's unexported
	// field, and under a verb that does not fit, %s and %q among them, its badVerb prints a pointer there again as
	// if it were the value given to fmt, a pointer to a struct in full, as &{...}. A diff printer that reads
	// unexported fields follows a whole chain of pointers. A function is only an address to both.
	sealed func() *contents
}

// Format prints the List as "namelist.List" under every verb.
func (List) Format(f fmt.State, _ rune) { fmt.Fprint(f, "namelist.List") } //nolint:errcheck // fmt.State's write reports nothing a Formatter could act on

// contents is what Read put in l, nil for a List it did not make.
func (l *List) contents() *contents {
	if l == nil || l.sealed == nil {
		return nil
	}
	return l.sealed()
}

// Read reads a list. A line is a SHA-256 in hex, 64 digits, then, if wanted, a letter count and a note. A blank
// line and one that starts with # are passed over. Any other line is a *LineError, and a list of no hash is
// ErrEmpty.
//
// A caller whose file also holds lines of its own can hand them over blank: the line numbers stay right.
func Read(data []byte) (*List, error) {
	c := &contents{rows: map[[sha256.Size]byte][]row{}}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\xef\xbb\xbf"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, r, ok := parseLine(line)
		if !ok {
			return nil, &LineError{Line: i + 1}
		}
		c.add(key, r)
	}
	if c.lines == 0 {
		return nil, ErrEmpty
	}
	slices.Sort(c.counts)
	return &List{sealed: func() *contents { return c }}, nil
}

// add takes one line's hash and row into c.
func (c *contents) add(key [sha256.Size]byte, r row) {
	c.lines++
	if !slices.Contains(c.rows[key], r) {
		c.rows[key] = append(c.rows[key], r)
	}
	if r.letters > 0 && !slices.Contains(c.counts, r.letters) {
		c.counts = append(c.counts, r.letters)
	}
}

// parseLine reads one list line that is neither blank nor a comment: its
// fields are split by spaces or tabs. A count of 0 is no count, so a line
// with a note and no count can be written.
func parseLine(line string) (key [sha256.Size]byte, r row, ok bool) {
	fields := strings.Fields(line)
	b, err := hex.DecodeString(fields[0])
	if err != nil || len(b) != sha256.Size {
		return key, r, false
	}
	if len(fields) > 1 {
		n, err := strconv.Atoi(fields[1])
		if err != nil || n < 0 || n > maxLetters || strings.Trim(fields[1], "0123456789") != "" {
			return key, r, false
		}
		r = row{letters: n, note: strings.Join(fields[2:], " ")}
	}
	return [sha256.Size]byte(b), r, true
}

// Len is how many lines of the list held a hash.
func (l *List) Len() int {
	c := l.contents()
	if c == nil {
		return 0
	}
	return c.lines
}

// find is the rows that carry the hash of s, nil when the list holds none.
func (c *contents) find(s string) []row {
	return c.rows[sha256.Sum256([]byte(s))]
}

// hashOf is the SHA-256 of s in lower-case hex.
func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Lines is the list lines for one name written in the clear: its words, the words run together, and, for a name
// joined by hyphens, the name as written. With count, a line of one unbroken word carries its letter count, which
// lets Find see it inside a longer word and also says how long the name is. An error never holds the name.
//
// A word is a run of letters, marks and digits, split where its case turns, as Find splits text. A name of no
// word, or of more than MaxWords, is refused.
func Lines(name string, count bool) ([]string, error) {
	ps, _ := words(name)
	switch {
	case len(ps) == 0:
		return nil, errors.New("a name holds no word")
	case len(ps) > MaxWords:
		return nil, fmt.Errorf("a name of %d words: the scan hashes runs of 1 to %d", len(ps), MaxWords)
	}
	folded := make([]string, len(ps))
	for i, p := range ps {
		folded[i] = p.word
	}
	counted := func(s string) string {
		if !count {
			return hashOf(s)
		}
		return hashOf(s) + " " + strconv.Itoa(utf8.RuneCountInString(s))
	}
	if len(ps) == 1 {
		return []string{counted(folded[0])}, nil
	}
	out := []string{hashOf(strings.Join(folded, " ")), counted(strings.Join(folded, ""))}
	if whole := strings.ToLower(strings.TrimSpace(name)); hyphenated(whole) {
		out = append(out, hashOf(whole))
	}
	return out, nil
}

// hyphenated is whether s is words joined by single hyphens and nothing
// else, the shape the hyphen rule hashes.
func hyphenated(s string) bool {
	runs := wordRun.FindAllStringIndex(s, -1)
	if len(runs) < 2 || runs[0][0] != 0 || runs[len(runs)-1][1] != len(s) {
		return false
	}
	for i := 1; i < len(runs); i++ {
		if s[runs[i-1][1]:runs[i][0]] != "-" {
			return false
		}
	}
	return true
}
