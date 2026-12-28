package leak

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// matcher is one list compiled once for the read of a blob in pieces, with the results of scan over its classes on
// lines as they stand, no code decoded: the same hits, per line, of the same classes, in the same order. It reaches
// them by reading a line as little as it can:
//
//   - A class that is a plain ASCII literal (a names line with no expression syntax) is found by one Aho-Corasick pass
//     over the line folded as regexp2 folds it, which also counts it.
//   - A class of patterns.json is run on a line only if the line holds a literal every match of it must hold, which
//     the same kind of pass finds. Those literals are derived from the pattern (see requiredLiterals); a pattern none
//     can be derived from is in the next group.
//   - Every other class is found by one alternation of them all, run once on the line, and only a line it matches is
//     scanned again class by class. A class the alternation cannot hold as it is (a back reference or a conditional,
//     whose group numbers it would move) is run on every line, alone.
type matcher struct {
	classes []class
	names   bool      // the classes are the names list
	binary  bool      // the lines read are a binary file's
	short   int       // the matches of a binary file not counted, since the caller set it to 0
	lit     *literals // the plain literal classes, counted; nil when none
	exact   *literals // the required literals of the classes in gated that are case-sensitive, found in the line
	fold    *literals // the same of the classes that fold case, found in the line folded
	gated   []int     // the classes run only on a line one of their literals is in
	any     *regexp2.Regexp
	rx      []int // the classes the alternation holds
	alone   []int // the classes run on every line
}

// plainName is a names line that regexp2 reads as a literal: ASCII letters, digits, and marks that are no syntax.
var plainName = regexp.MustCompile(`^[A-Za-z0-9 _\-/,:;@'"!%&=<>~#]+$`)

// numbered is a pattern whose meaning hangs on group numbers: a back reference or a conditional.
var numbered = regexp.MustCompile(`\\[1-9]|\\k<|\(\?\(`)

// newMatcher compiles classes once. names is true for the names list, whose lines are folded and whose plain lines
// are literals; patterns.json's classes are the other list, whose literals are derived.
func newMatcher(classes []class, names bool) (*matcher, error) {
	m := &matcher{classes: classes, names: names}
	var alts []string
	var lits []string
	var litCls []int
	var exactLits, foldLits []string
	var exactCls, foldCls []int
	for i, c := range classes {
		src := c.src
		if names && plainName.MatchString(src) {
			lits, litCls = append(lits, strings.ToLower(src)), append(litCls, i)
			continue
		}
		if numbered.MatchString(src) {
			m.alone = append(m.alone, i)
			continue
		}
		if !names {
			if req, ok := requiredLiterals(src, c.opts&regexp2.IgnoreCase != 0); ok {
				m.gated = append(m.gated, i)
				for _, l := range req {
					if l.fold {
						foldLits, foldCls = append(foldLits, l.text), append(foldCls, i)
					} else {
						exactLits, exactCls = append(exactLits, l.text), append(exactCls, i)
					}
				}
				continue
			}
		}
		flags := ""
		if c.opts&regexp2.IgnoreCase != 0 {
			flags += "i"
		}
		if c.opts&regexp2.Multiline != 0 {
			flags += "m"
		}
		if c.opts&regexp2.Singleline != 0 {
			flags += "s"
		}
		if names {
			// parseNames has refused every line listEdges does not read.
			src, _, _ = listEdges(src)
		} else {
			src = jsEdges(src)
		}
		if flags != "" {
			alts = append(alts, "(?"+flags+":"+src+")")
		} else {
			alts = append(alts, "(?:"+src+")")
		}
		m.rx = append(m.rx, i)
	}
	if len(alts) > 0 {
		re, err := regexp2.Compile(strings.Join(alts, "|"), regexp2.ECMAScript)
		if err != nil {
			// An alternation regexp2 cannot compile leaves each class to be run alone, as scan does.
			m.alone, m.rx = append(m.alone, m.rx...), nil
		} else {
			re.MatchTimeout = matchTimeout
			m.any = re
		}
	}
	if len(lits) > 0 {
		m.lit = newLiterals(lits, litCls)
	}
	if len(exactLits) > 0 {
		m.exact = newLiterals(exactLits, exactCls)
	}
	if len(foldLits) > 0 {
		m.fold = newLiterals(foldLits, foldCls)
	}
	return m, nil
}

// literal is a string every match of a pattern holds, and whether it is found with case folded.
type literal struct {
	text string
	fold bool
}

// cutLookarounds is src with each lookahead and lookbehind, taken whole with its sets, escapes and inner groups,
// written as an empty group. A lookaround only narrows a match, so what is left holds every literal the pattern
// holds. ok is false for a pattern whose lookarounds cannot be told apart for certain: one never closed, or a set
// that is never closed, starts with ] or holds a bare [, a comment, which may hold a ) that closes nothing, and a
// \c escape, whose next character is part of it. It is false too for what Go and regexp2 read differently, of which
// no gate can be made: \Q and \x{, plain letters to regexp2; a repeat count with a leading zero, as {02}, plain
// letters to Go; and a character outside ASCII, as a long s, which Go reads as an S where case folds.
func cutLookarounds(src string) (string, bool) {
	if strings.IndexFunc(src, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		return "", false
	}
	var out strings.Builder
	depth, from, inSet := 0, 0, false // depth counts the groups open in the lookaround being cut, itself too
	for i := 0; i < len(src); i++ {
		switch c := src[i]; {
		case apart.MatchString(src[i:]):
			return "", false
		case c == '\\':
			i++
		case inSet:
			if c == '[' {
				return "", false
			}
			inSet = c != ']'
		case c == '[':
			if strings.HasPrefix(strings.TrimPrefix(src[i+1:], "^"), "]") {
				return "", false
			}
			inSet = true
		case strings.HasPrefix(src[i:], "(?#"):
			return "", false
		case depth == 0 && lookaround.MatchString(src[i:]):
			out.WriteString(src[from:i])
			depth = 1
		case depth > 0 && c == '(':
			depth++
		case depth > 0 && c == ')':
			if depth--; depth == 0 {
				out.WriteString("(?:)") // so a quantifier on the lookaround does not move to the atom before it
				from = i + 1
			}
		}
	}
	if depth != 0 || inSet {
		return "", false
	}
	out.WriteString(src[from:])
	return out.String(), true
}

// apart is the opening of what leaves a pattern with no gate: \c, \Q, \x{ and a repeat count with a leading zero.
var apart = regexp.MustCompile(`^(\\(c|Q|x\{)|\{(\d*,)?0\d)`)

// lookaround is the opening of a lookahead or lookbehind.
var lookaround = regexp.MustCompile(`^\(\?<?[!=]`)

// requiredLiterals is a set of literals of which every match of the pattern src holds at least one, in Go's reading
// of the pattern after its lookarounds are cut out; ok is false when none is found, and for a pattern Go does not
// read, so the class has no gate and runs on every line. A literal that folds is ASCII, so that folding the line
// as regexp2 does (each rune to its lower case) and the literal in lower case meet.
func requiredLiterals(src string, fold bool) ([]literal, bool) {
	text, ok := cutLookarounds(src)
	if !ok {
		return nil, false
	}
	if fold {
		text = "(?i)" + text
	}
	re, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		return nil, false
	}
	set := required(re)
	if len(set) == 0 {
		return nil, false
	}
	return set, true
}

// required is the literals of which every match of re holds one, nil when it finds none.
func required(re *syntax.Regexp) []literal {
	switch re.Op {
	case syntax.OpLiteral:
		fold := re.Flags&syntax.FoldCase != 0
		var b strings.Builder
		for _, r := range re.Rune {
			if fold {
				r = unicode.ToLower(r)
				if r >= utf8.RuneSelf {
					return nil
				}
			}
			b.WriteRune(r)
		}
		if b.Len() == 0 {
			return nil
		}
		return []literal{{b.String(), fold}}
	case syntax.OpCharClass:
		if r, ok := oneLetter(re.Rune); ok {
			return []literal{{string(r), true}}
		}
	case syntax.OpCapture, syntax.OpPlus:
		return required(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return required(re.Sub[0])
		}
	case syntax.OpConcat:
		var best []literal
		run := "" // the letters spelled one after another just before here, each in either case
		for _, sub := range re.Sub {
			s := required(sub)
			if better(s, best) {
				best = s
			}
			if (sub.Op != syntax.OpLiteral && sub.Op != syntax.OpCharClass) || len(s) != 1 || !s[0].fold {
				run = ""
				continue
			}
			run += s[0].text
			if spelled := []literal{{run, true}}; better(spelled, best) {
				best = spelled
			}
		}
		return best
	case syntax.OpAlternate:
		var all []literal
		for _, sub := range re.Sub {
			s := required(sub)
			if s == nil {
				return nil
			}
			all = append(all, s...)
		}
		if len(all) > 64 {
			return nil
		}
		return all
	}
	return nil
}

// oneLetter is the ASCII character that every rune of a set lowers to, as [Ss] lowers to s; ok is false for any
// other set. ranges are the set's, in pairs.
func oneLetter(ranges []rune) (one rune, ok bool) {
	for i := 0; i+1 < len(ranges); i += 2 {
		lo, hi := ranges[i], ranges[i+1]
		if hi-lo > 1 {
			return 0, false
		}
		for r := lo; r <= hi; r++ {
			l := unicode.ToLower(r)
			if l >= utf8.RuneSelf || (ok && l != one) {
				return 0, false
			}
			one, ok = l, true
		}
	}
	return one, ok
}

// better is whether the literal set a gates better than b: a longer shortest literal, then fewer literals.
func better(a, b []literal) bool {
	if len(a) == 0 {
		return false
	}
	if len(b) == 0 {
		return true
	}
	short := func(s []literal) int {
		n := len(s[0].text)
		for _, l := range s {
			n = min(n, len(l.text))
		}
		return n
	}
	if sa, sb := short(a), short(b); sa != sb {
		return sa > sb
	}
	return len(a) < len(b)
}

// lineState is one line, read as the matchers of a piece ask: its bytes, those folded as regexp2 folds, its runes.
type lineState struct {
	line                         string
	piece                        string // the piece the line is in
	start                        int    // where the line starts in it
	at                           pieceAt
	raw, folded                  []byte
	runes                        []rune
	haveRaw, haveFold, haveRunes bool
}

func (l *lineState) reset(line string) {
	l.line = line
	l.haveRaw, l.haveFold, l.haveRunes = false, false, false
}

func (l *lineState) rawBytes() []byte {
	if !l.haveRaw {
		l.raw, l.haveRaw = append(l.raw[:0], l.line...), true
	}
	return l.raw
}

func (l *lineState) foldedBytes() []byte {
	if !l.haveFold {
		l.folded = l.folded[:0]
		for _, r := range l.line {
			l.folded = utf8.AppendRune(l.folded, unicode.ToLower(r))
		}
		l.haveFold = true
	}
	return l.folded
}

func (l *lineState) runesOf() []rune {
	if !l.haveRunes {
		l.runes = l.runes[:0]
		for _, r := range l.line {
			l.runes = append(l.runes, r)
		}
		l.haveRunes = true
	}
	return l.runes
}

// scanPiece scans each line of piece against each matcher once, and returns the hits, per line, in scan's order.
// ctx's deadline is read between lines: a piece read past it is an error, never a pass.
func scanPiece(ctx context.Context, ms []*matcher, piece string) ([][]hit, error) {
	return scanPieceAt(ctx, ms, piece, pieceAt{})
}

// scanPieceAt is scanPiece for a piece of a file, at being where it stands there.
func scanPieceAt(ctx context.Context, ms []*matcher, piece string, at pieceAt) ([][]hit, error) {
	out := make([][]hit, len(ms))
	counts := make([][]int, len(ms))
	gate := make([][]int, len(ms))
	for i, m := range ms {
		counts[i] = make([]int, len(m.classes))
		gate[i] = make([]int, len(m.classes))
	}
	ls := lineState{piece: piece, at: at}
	var second secondReading
	n, next := 0, 0
	for raw := range strings.SplitSeq(piece, "\n") {
		n++
		ls.start, next = next, next+len(raw)+1
		if n%1024 == 0 {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("the read passed the hook's deadline: %w", context.Cause(ctx))
			}
		}
		ls.reset(strings.TrimSuffix(raw, "\r"))
		for i, m := range ms {
			hs, err := m.line(&ls, &second, counts[i], gate[i], n)
			if err != nil {
				return nil, err
			}
			out[i] = append(out[i], hs...)
		}
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the read passed the hook's deadline: %w", context.Cause(ctx))
	}
	return out, nil
}

// line is the hits of one line, as scan finds them: each class in order, each of its matches a hit unless allowed.
// A line of a binary file that holds a backslash before a slash is read by the names list once more, with every
// such backslash taken away, and a class has the hits of the reading with more of them.
func (m *matcher) line(ls *lineState, second *secondReading, counts, gate []int, n int) ([]hit, error) {
	bare, again, found, err := m.findReadings(ls, second, counts, gate)
	if err != nil || !found {
		return nil, err
	}
	var hs []hit
	for ci, k := range counts {
		if k == 0 && (again == nil || again[ci] == 0) {
			continue
		}
		c := &m.classes[ci]
		if m.names && m.binary {
			// The count alone says nothing of where a match stands, so the matches are found again.
			if k, err = m.binaryHits(c, ls, bare); errors.Is(err, errPastTime) {
				return nil, fmt.Errorf("a pattern of class %s ran past its time", c.name)
			} else if err != nil {
				return nil, err
			}
		}
		if whole, err := c.wholeLine(ls.line, m.binary); err != nil {
			return nil, err
		} else if whole {
			continue
		}
		for range k {
			hs = append(hs, hit{n, c})
		}
	}
	return hs, nil
}

// findReadings is find for the line of ls and for its second reading, when it has one, and reports whether any class
// matched in either. The second reading and its counts, both held in second, are nil for a line read once.
func (m *matcher) findReadings(ls *lineState, second *secondReading, counts, gate []int) (*lineState, []int, bool, error) {
	found, err := m.find(ls, counts, gate)
	if err != nil || !m.names || !m.binary || !strings.Contains(ls.line, `\/`) {
		return nil, nil, found, err
	}
	bare, again := ls.unslashed(&second.line), second.countsOf(len(m.classes))
	more, err := m.find(bare, again, gate)
	return bare, again, found || more, err
}

// binaryHits is how many matches of c count in a line of a binary file, bare being its second reading or nil: the
// greater of the two readings' counts. The matches seen and not counted are added to m.short.
func (m *matcher) binaryHits(c *class, ls, bare *lineState) (int, error) {
	n, short, err := counted(c, ls)
	if err != nil || bare == nil {
		m.short += short
		return n, err
	}
	n2, short2, err := counted(c, bare)
	m.short += max(n+short, n2+short2) - max(n, n2)
	return max(n, n2), err
}

// secondReading holds what the second reading of a line needs, kept from one line of a piece to the next.
type secondReading struct {
	line   lineState
	counts []int
}

// countsOf is a count for each of n classes, find clearing them.
func (s *secondReading) countsOf(n int) []int {
	s.counts = slices.Grow(s.counts[:0], n)[:n]
	return s.counts
}

// writeUnslashed writes line to text without the backslashes directly before a slash.
func writeUnslashed(text *strings.Builder, line string) {
	from := 0
	for i := 0; i < len(line); i++ {
		if line[i] != '/' {
			continue
		}
		to := i
		for to > from && line[to-1] == '\\' {
			to--
		}
		text.WriteString(line[from:to])
		from = i
	}
	text.WriteString(line[from:])
}

// unslashed makes into ls with every backslash directly before a slash taken away from its line, beside as much of
// the piece as the rule of a short match reads, and returns into, whose buffers are kept.
func (l *lineState) unslashed(into *lineState) *lineState {
	// The rule reads leastRun characters, each with one NUL at most before the next, well inside this.
	const beside = 64
	end := l.start + len(l.line)
	lo, hi := max(0, l.start-beside), min(len(l.piece), end+beside)
	// One string holds what is read beside the line and, inside it, the line.
	var text strings.Builder
	text.Grow(hi - lo)
	text.WriteString(l.piece[lo:l.start])
	writeUnslashed(&text, l.line)
	stop := text.Len()
	text.WriteString(l.piece[end:hi])
	piece := text.String()
	into.reset(piece[l.start-lo : stop])
	into.piece, into.start = piece, l.start-lo
	into.at = pieceAt{before: l.at.before || lo > 0, after: l.at.after || hi < len(l.piece), seen: l.at.seen - lo}
	return into
}

// find counts the matches of each class in the line of ls into counts, and reports whether any matched.
func (m *matcher) find(ls *lineState, counts, gate []int) (bool, error) {
	clear(counts)
	found := m.lit != nil && m.lit.count(ls.foldedBytes(), counts)
	due, err := m.due(ls, gate)
	if err != nil {
		return false, err
	}
	for _, ci := range due {
		hit, err := m.scanClass(ls, counts, ci)
		if err != nil {
			return false, err
		}
		found = found || hit
	}
	return found, nil
}

// due are the classes, no plain literal, to run on the line of ls.
func (m *matcher) due(ls *lineState, gate []int) ([]int, error) {
	var due []int
	if len(m.gated) > 0 {
		clear(gate)
		if m.exact != nil {
			m.exact.count(ls.rawBytes(), gate)
		}
		if m.fold != nil {
			m.fold.count(ls.foldedBytes(), gate)
		}
		for _, ci := range m.gated {
			if gate[ci] > 0 {
				due = append(due, ci)
			}
		}
	}
	if m.any != nil {
		ok, err := m.any.MatchRunes(ls.runesOf())
		if err != nil {
			return nil, errors.New("a pattern of the list ran past its time")
		}
		if ok {
			due = append(due, m.rx...)
		}
	}
	return append(due, m.alone...), nil
}

// scanClass counts the matches of the class numbered ci in the line of ls, and reports whether any is not allowed.
func (m *matcher) scanClass(ls *lineState, counts []int, ci int) (bool, error) {
	c := &m.classes[ci]
	found := false
	err := c.matches(ls.runesOf(), func(mt *regexp2.Match) error {
		part := ""
		if g := mt.GroupByNumber(c.group); g != nil {
			part = g.String()
		}
		allowed, err := c.allows(part)
		if !allowed {
			counts[ci]++
			found = true
		}
		return err
	})
	if errors.Is(err, errPastTime) {
		return found, fmt.Errorf("a pattern of class %s ran past its time", c.name)
	}
	return found, err
}

// literals is an Aho-Corasick automaton over literals, each a class, as a table: one row for each state, one column
// for each byte any literal holds, and column 0 for every other byte.
type literals struct {
	col   [256]uint8 // a byte's column
	width int
	delta []int32   // state*width+column: the state after that byte
	out   [][]int32 // the literals that end at each state
	lens  []int
	class []int
	last  []int // per literal, the end of its last counted match in the line being read
}

func newLiterals(lits []string, class []int) *literals {
	a := &literals{class: class, last: make([]int, len(lits)), width: 1}
	for _, l := range lits {
		for i := 0; i < len(l); i++ {
			if a.col[l[i]] == 0 {
				if a.width == 256 {
					panic("literals: more distinct bytes than a byte table holds")
				}
				a.col[l[i]] = uint8(a.width)
				a.width++
			}
		}
	}
	// The trie, then the fail links and the completed table, state by state in breadth order.
	a.delta = make([]int32, a.width)
	a.out = [][]int32{nil}
	for li, l := range lits {
		s := int32(0)
		for i := 0; i < len(l); i++ {
			c := int(a.col[l[i]])
			t := a.delta[int(s)*a.width+c]
			if t == 0 {
				t = int32(len(a.out))
				a.delta = append(a.delta, make([]int32, a.width)...)
				a.out = append(a.out, nil)
				a.delta[int(s)*a.width+c] = t
			}
			s = t
		}
		a.out[s] = append(a.out[s], int32(li))
		a.lens = append(a.lens, len(l))
	}
	fail := make([]int32, len(a.out))
	var queue []int32
	for c := 1; c < a.width; c++ {
		if t := a.delta[c]; t != 0 {
			queue = append(queue, t)
		}
	}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		a.out[s] = append(a.out[s], a.out[fail[s]]...)
		for c := 1; c < a.width; c++ {
			t := a.delta[int(s)*a.width+c]
			f := a.delta[int(fail[s])*a.width+c]
			if t == 0 {
				a.delta[int(s)*a.width+c] = f
				continue
			}
			fail[t] = f
			queue = append(queue, t)
		}
	}
	for s := range a.out {
		a.out[s] = slices.Clip(a.out[s])
	}
	return a
}

// count adds to counts, per class, the matches of each literal in text that do not overlap an earlier counted match
// of the same literal: the leftmost matches FindNextMatch counts. It reports whether any matched.
func (a *literals) count(text []byte, counts []int) bool {
	clear(a.last)
	found := false
	s := int32(0)
	for i, b := range text {
		s = a.delta[int(s)*a.width+int(a.col[b])]
		for _, li := range a.out[s] {
			start := i + 1 - a.lens[li]
			if start >= a.last[li] {
				a.last[li] = i + 1
				counts[a.class[li]]++
				found = true
			}
		}
	}
	return found
}
