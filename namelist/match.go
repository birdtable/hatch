package namelist

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// span is one word of a text, folded, and the bytes it lies on.
type span struct {
	word       string
	start, end int
}

// The patterns words splits text by: a run of letters, marks and digits;
// within it, a part, upper-case letters and then the rest; and a part's
// upper-case head, and the lower-case letter that may follow it.
var (
	wordRun   = regexp.MustCompile(`[\p{L}\p{M}\p{Nd}]+`)
	casePart  = regexp.MustCompile(`[\p{Lu}\p{Lt}]*[^\p{Lu}\p{Lt}]*`)
	upperHead = regexp.MustCompile(`^[\p{Lu}\p{Lt}]+`)
	lowerNext = regexp.MustCompile(`^\p{Ll}`)
)

// words is text's words, each folded to lower case: a word is a run of
// letters, marks and digits, split where its case turns (parts). Each run is
// also in wholes, folded, as it stands.
func words(text string) (ps, wholes []span) {
	for _, run := range wordRun.FindAllStringIndex(text, -1) {
		ps = append(ps, parts(text, run[0], run[1])...)
		wholes = append(wholes, span{strings.ToLower(text[run[0]:run[1]]), run[0], run[1]})
	}
	return ps, wholes
}

// parts splits the run of letters, marks and digits at text[start:end]
// where its case turns: before an upper-case letter that follows a
// lower-case one or a digit, and before the last of two or more upper-case
// letters that a lower-case one follows, so HTTPServer is HTTP and Server.
func parts(text string, start, end int) []span {
	var out []span
	add := func(s, e int) { out = append(out, span{strings.ToLower(text[s:e]), s, e}) }
	for _, m := range casePart.FindAllStringIndex(text[start:end], -1) {
		s, e := start+m[0], start+m[1]
		if s == e {
			continue
		}
		head := upperHead.FindString(text[s:e])
		if rs := []rune(head); len(rs) > 1 && lowerNext.MatchString(text[s+len(head):e]) {
			at := s + len(head) - len(string(rs[len(rs)-1]))
			add(s, at)
			add(at, e)
			continue
		}
		add(s, e)
	}
	return out
}

// turns is each of runs cut where its script turns, before a letter of another script than the letter before it, and
// whether any was cut. A mark, a digit and a letter that no one script owns stay with what is before them. It is a
// reading beside words', never in its place: a name that mixes scripts is one run there.
func turns(text string, runs []span) (segs []span, turned bool) {
	add := func(s, e int) { segs = append(segs, span{strings.ToLower(text[s:e]), s, e}) }
	for _, run := range runs {
		from := run.start
		var last *unicode.RangeTable
		for i, r := range text[run.start:run.end] {
			now := scriptOf(r, last)
			if now == nil {
				continue
			}
			if last != nil && now != last {
				add(from, run.start+i)
				from, turned = run.start+i, true
			}
			last = now
		}
		add(from, run.end)
	}
	return segs, turned
}

// scriptOf is the script of the letter r, or nil when r is no letter or no one script owns it. likely is tried first.
func scriptOf(r rune, likely *unicode.RangeTable) *unicode.RangeTable {
	switch {
	case !unicode.IsLetter(r) || unicode.In(r, unicode.Common, unicode.Inherited):
		return nil
	case likely != nil && unicode.Is(likely, r):
		return likely
	}
	for _, t := range unicode.Scripts {
		if unicode.Is(t, r) {
			return t
		}
	}
	return nil
}

// Match is one place in the text given to Find. It shows nothing of the list and nothing of the text, and
// prints its two offsets and no more. Compare two matches by Start and End: == does not compile on them, and
// reflect.DeepEqual is false for any match Find made.
type Match struct {
	Start, End int // bytes of the text: text[Start:End]
	// notes gives the notes of the lines found here. A function for the reason List.sealed is one.
	notes func() []string
}

// Format prints the two offsets under every verb.
func (m Match) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "{%d %d}", m.Start, m.End) } //nolint:errcheck // fmt.State's write reports nothing a Formatter could act on

// HasNote is whether a line of the list that was found here carries this note. It tells a caller nothing it did
// not bring.
func (m Match) HasNote(note string) bool {
	return m.notes != nil && slices.Contains(m.notes(), note)
}

// hit is one place a rule found a name, with the note of each row that carries it.
type hit struct {
	start, end int
	notes      []string
}

// maxWindows is how many words the letter-count rule remembers before it
// starts over.
const maxWindows = 1 << 16

// search is one call of Find: the list, and what the letter-count rule found
// in each word it has met in this text, by the word folded, as a text repeats
// its words. It is the call's own, so Find writes nothing in the List.
type search struct {
	*contents
	windows map[string][]row
}

// Find is each place in text where a name of the list stands, once each, in order of Start and then End. Places may
// overlap. A name is found whatever its letter case, as separate words, run together, split where its case turns,
// joined by hyphens, beside a letter of another script, and, where its line carries a letter count, inside a longer
// word.
//
// Text is read as UTF-8, and any other byte parts words: a caller with another encoding decodes first.
//
// Find panics on a List that Read did not make: no answer would look like a clean text.
func (l *List) Find(text string) []Match {
	c := l.contents()
	if c == nil {
		panic("namelist: Find on a List that Read did not make") //nolint:forbidigo // go.errors.3: a programmer's error, and any answer would look like a clean text
	}
	s := &search{contents: c, windows: map[string][]row{}}
	return merged(s.hits(text))
}

// hits is what each rule finds in text, in no order, a place once for each rule
// that finds it. It is the union of the rules, so a name any finds is found:
//
// Every row is looked for as a run of 1 to MaxWords words, hashed joined by
// one space, and as a whole run of letters, marks and digits whatever its
// case; a run may cross a line break. And as words joined by single hyphens,
// hashed as written: each run of 2 to MaxWords such words, and the whole chain.
//
// A row that carries a letter count is also looked for inside every word: each
// stretch of that many letters, so a name glued in lower case to another word
// is found.
//
// Where a run's script turns, the pieces (turns) are read once more by the same
// rules, so a name written right against a letter of another script is found.
func (s *search) hits(text string) []hit {
	ps, wholes := words(text)
	var out []hit
	add := func(start, end int, rows []row) {
		if len(rows) > 0 {
			out = append(out, hit{start, end, notesOf(rows)})
		}
	}
	s.runs(ps, add)
	for _, w := range wholes {
		add(w.start, w.end, s.find(w.word))
		add(w.start, w.end, s.inside(w.word))
	}
	s.hyphens(text, wholes, add)
	if segs, turned := turns(text, wholes); turned {
		var cut []span
		for _, g := range segs {
			cut = append(cut, parts(text, g.start, g.end)...)
			add(g.start, g.end, s.find(g.word))
		}
		s.runs(cut, add)
		s.hyphens(text, segs, add)
	}
	return out
}

// merged is hits as matches: in order, each place once, with the notes of all that found it.
func merged(hits []hit) []Match {
	slices.SortFunc(hits, func(a, b hit) int { return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.end, b.end)) })
	var once []hit
	for _, h := range hits {
		if n := len(once); n > 0 && once[n-1].start == h.start && once[n-1].end == h.end {
			for _, note := range h.notes {
				if !slices.Contains(once[n-1].notes, note) {
					once[n-1].notes = append(once[n-1].notes, note)
				}
			}
			continue
		}
		once = append(once, h)
	}
	var out []Match
	for _, h := range once {
		notes := h.notes
		out = append(out, Match{Start: h.start, End: h.end, notes: func() []string { return notes }})
	}
	return out
}

// runs gives add each run of 1 to MaxWords words of ps, joined by one space, that the list holds.
func (s *search) runs(ps []span, add func(start, end int, rows []row)) {
	for i := range ps {
		var run strings.Builder
		for k := 0; k < MaxWords && i+k < len(ps); k++ {
			if k > 0 {
				run.WriteByte(' ')
			}
			run.WriteString(ps[i+k].word)
			add(ps[i].start, ps[i+k].end, s.find(run.String()))
		}
	}
}

// inside is the rows the letter-count rule finds in word, a folded run of
// letters, marks and digits: each stretch of n letters, for each count n a
// row carries, whose hash the list holds.
func (s *search) inside(word string) []row {
	if len(s.counts) == 0 {
		return nil
	}
	if found, met := s.windows[word]; met {
		return found
	}
	var found []row
	rs := []rune(word)
	for _, n := range s.counts {
		for i := 0; i+n <= len(rs); i++ {
			found = append(found, s.find(string(rs[i:i+n]))...)
		}
	}
	if len(s.windows) >= maxWindows {
		clear(s.windows)
	}
	s.windows[word] = found
	return found
}

// hyphens gives add each run of 2 to MaxWords words of text joined by single
// hyphens, and each whole chain of them, that the list holds as written,
// folded.
func (s *search) hyphens(text string, wholes []span, add func(start, end int, rows []row)) {
	for i := 0; i < len(wholes); {
		j := i
		for j+1 < len(wholes) && text[wholes[j].end:wholes[j+1].start] == "-" {
			j++
		}
		for a := i; a < j; a++ {
			for b := a + 1; b <= j && b-a < MaxWords; b++ {
				add(wholes[a].start, wholes[b].end, s.find(strings.ToLower(text[wholes[a].start:wholes[b].end])))
			}
		}
		if j-i >= MaxWords {
			add(wholes[i].start, wholes[j].end, s.find(strings.ToLower(text[wholes[i].start:wholes[j].end])))
		}
		i = j + 1
	}
}

// notesOf is the note of each row that carries one, each once.
func notesOf(rows []row) []string {
	var out []string
	for _, r := range rows {
		if r.note != "" && !slices.Contains(out, r.note) {
			out = append(out, r.note)
		}
	}
	return out
}
