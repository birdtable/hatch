package leak

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
	"github.com/dlclark/regexp2/syntax"
)

// The shared check reads a word as ASCII letters, digits and _. regexp2 in ECMAScript mode reads \w so, and \b by
// Unicode letters, so \b and \B are written out before an expression is compiled.
const (
	word    = `[0-9A-Z_a-z]`
	edge    = `(?-i:(?<=` + word + `)(?!` + word + `)|(?<!` + word + `)(?=` + word + `))`
	notEdge = `(?-i:(?<=` + word + `)(?=` + word + `)|(?<!` + word + `)(?!` + word + `))`

	// A line of the names list: its \b and \B, and its ^ and $. The sets are read with case, as above.
	listEdge     = `(?:\b|` + edge + `)`
	listNotEdge  = `(?:\B|` + notEdge + `)`
	noWordBefore = `(?-i:(?<!` + word + `))`
	noWordAfter  = `(?-i:(?!` + word + `))`
)

// compile compiles src with word edges read as the shared check reads them.
func compile(src string, opts regexp2.RegexOptions) (*regexp2.Regexp, error) {
	re, err := regexp2.Compile(jsEdges(src), opts)
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}
	return re, nil
}

// bothCases is a set that reads the same with and without case. regexp2 lowers a character before it looks in a set,
// which takes the dotted capital I and the Kelvin sign for i and k, and the shared check does not; such a set, with its
// repeat, is read with case.
var bothCases = regexp.MustCompile(`\[(?:\\w|A-Za-z|0-9|_|\.|-)*(?:\\w|A-Za-z)(?:\\w|A-Za-z|0-9|_|\.|-)*\](?:[+*?]\??|\{[0-9,]+\}\??)?`)

// jsEdges is an expression of the shared patterns as it is compiled: the shared check's word edges, and its reading
// of a two-case set.
func jsEdges(src string) string {
	return bothCases.ReplaceAllString(writeEdges(src, edge, notEdge), "(?-i:$0)")
}

// listEdges is a line of the names list as it is compiled. Each \b and \B takes either edge, the shared check's or
// Go's: by the shared check's alone a name that starts or ends with a letter outside ASCII would be lost, also where
// the line matches that letter without holding it. A ^ is read as no ASCII word character before here, and a $ as
// none after here.
//
// A \w or a \W is read with case, and so is a set that holds one and reads no differently for it: by the dotted
// capital I and the Kelvin sign, which are no word characters.
//
// unread is why a line is not read at all, with a ^ or without, in words that hold nothing of the line: an escaped
// letter that is not one of readEscape, a flag, a [ inside a set, a ] first in one, or a set that the engines that
// read the list do not read alike. ok is false for a line that
// has a ^ or a $ and also: one of them in a negative lookaround, an atomic group or a conditional; or a part that
// reads a group elsewhere (a back reference, a conditional, a balancing group).
func listEdges(src string) (expr, unread string, ok bool) {
	var l listLine
	for i := 0; i < len(src); {
		i += l.read(src[i:])
	}
	return l.out.String(), l.unread, !l.anchored || !l.refused
}

// Why a line of the names list is not read.
const (
	unreadEscape = "has an escape this check does not read"
	unreadFlag   = "sets a flag, which this check does not read"
	unreadOpen   = `has a [ in a set that is not written \[`
	unreadClose  = `has a ] first in a set that is not written \]`
	unreadSet    = `has a set with \w or \W beside what is not read with them, or with \- at an end of a range`
)

var (
	// escapedLetter is an escape of a letter, and readEscape one of those a line may hold. A \u that names half of a
	// surrogate pair is not one: an engine that reads UTF-16 finds it, and regexp2 reads runes.
	escapedLetter = regexp.MustCompile(`^\\\pL`)
	readEscape    = regexp.MustCompile(
		`^\\(?:[bBdDsSwWtnrfv]|x[0-9A-Fa-f]{2}|u(?:[0-9A-CEFa-cef][0-9A-Fa-f]{3}|[Dd][0-7][0-9A-Fa-f]{2}))`)
	// setsFlag is the start of a group that turns a flag on or off.
	setsFlag = regexp.MustCompile(`^\(\?[-+A-Za-z]+[):]`)
)

// listLine is what listEdges holds as it reads a line.
type listLine struct {
	out                      strings.Builder
	closed                   []bool // per open group, whether an anchor in it is refused
	inSet, anchored, refused bool
	cased                    bool // the open set is read with case
	unread                   string
}

// refuse keeps the first reason the line is not read.
func (l *listLine) refuse(why string) {
	if l.unread == "" {
		l.unread = why
	}
}

// read reads the part that starts rest and returns its length.
func (l *listLine) read(rest string) int {
	switch ch := rest[0]; {
	case ch == '\\' && len(rest) > 1:
		return l.escape(rest)
	case l.inSet:
		return l.inside(ch)
	case ch == '[':
		return l.openSet(rest)
	case ch == '(':
		return l.open(rest)
	case ch == ')' && len(l.closed) > 0:
		l.closed = l.closed[:len(l.closed)-1]
	case ch == '^' || ch == '$':
		l.anchor(ch)
		return 1
	}
	l.out.WriteByte(rest[0])
	return 1
}

// openSet reads the [ that starts rest.
func (l *listLine) openSet(rest string) int {
	if strings.HasPrefix(rest, "[]") || strings.HasPrefix(rest, "[^]") {
		l.refuse(unreadClose)
	}
	set := readSet(rest[1:])
	if set.mixed() || set.dashEnd {
		l.refuse(unreadSet)
	}
	if set.withCase() {
		l.out.WriteString("(?-i:")
		l.cased = true
	}
	l.inSet = true
	l.out.WriteByte('[')
	return 1
}

// inside reads a byte of a set that starts no escape.
func (l *listLine) inside(ch byte) int {
	l.out.WriteByte(ch)
	switch ch {
	case '[':
		l.refuse(unreadOpen)
	case ']':
		l.inSet = false
		if l.cased {
			l.out.WriteByte(')')
			l.cased = false
		}
	}
	return 1
}

// escape reads the escape that starts rest.
func (l *listLine) escape(rest string) int {
	if escapedLetter.MatchString(rest) && !readEscape.MatchString(rest) {
		l.refuse(unreadEscape)
	}
	switch next := rest[1]; {
	case !l.inSet && next == 'b':
		l.out.WriteString(listEdge)
	case !l.inSet && next == 'B':
		l.out.WriteString(listNotEdge)
	case !l.inSet && (next == 'w' || next == 'W'):
		l.out.WriteString("(?-i:" + rest[:2] + ")")
	default:
		l.refused = l.refused || !l.inSet && next >= '1' && next <= '9'
		l.out.WriteString(rest[:2])
	}
	return 2
}

// open reads the start of the group, or the comment, that starts rest.
func (l *listLine) open(rest string) int {
	if setsFlag.MatchString(rest) {
		l.refuse(unreadFlag)
	}
	if strings.HasPrefix(rest, "(?#") {
		// A comment is copied as it is, to its first ).
		n := strings.IndexByte(rest, ')') + 1
		if n == 0 {
			n = len(rest)
		}
		l.out.WriteString(rest[:n])
		return n
	}
	conditional := strings.HasPrefix(rest, "(?(")
	l.refused = l.refused || conditional || balancing.MatchString(rest)
	l.closed = append(l.closed, l.shut() || conditional || strings.HasPrefix(rest, "(?!") ||
		strings.HasPrefix(rest, "(?<!") || strings.HasPrefix(rest, "(?>"))
	l.out.WriteByte('(')
	return 1
}

// shut is whether an anchor here is refused.
func (l *listLine) shut() bool {
	return len(l.closed) > 0 && l.closed[len(l.closed)-1]
}

// anchor writes a ^ or a $.
func (l *listLine) anchor(ch byte) {
	l.anchored = true
	l.refused = l.refused || l.shut()
	if ch == '^' {
		l.out.WriteString(noWordBefore)
	} else {
		l.out.WriteString(noWordAfter)
	}
}

// setHolds is what a set holds that bears on whether it is read with case.
type setHolds struct {
	word, notWord bool // \w, \W
	letter        bool // a letter, alone or in a range
	wide          bool // a character outside ASCII
	dashEnd       bool // an escaped - at an end of a range
}

// mixed is whether \w or \W stands beside what reads differently with it: \w beside a character outside ASCII, and
// \W beside a letter or beside \w.
func (s setHolds) mixed() bool {
	return s.word && (s.wide || s.notWord) || s.notWord && s.letter
}

// withCase is whether the set is read with case: it holds \w or \W, and nothing that reading would change.
func (s setHolds) withCase() bool {
	return (s.word || s.notWord) && !s.mixed()
}

// readSet reads a set from after its [ to its ].
func readSet(body string) (s setHolds) {
	body = strings.TrimPrefix(body, "^")
	for body != "" && body[0] != ']' {
		dash := strings.HasPrefix(body, `\-`)
		lo, class, n := setMember(body)
		body = body[n:]
		if class != 0 {
			s.word = s.word || class == 'w'
			s.notWord = s.notWord || class == 'W'
			continue
		}
		hi := lo
		if len(body) > 1 && body[0] == '-' && body[1] != ']' {
			if r, c, k := setMember(body[1:]); c == 0 {
				s.dashEnd = s.dashEnd || dash || strings.HasPrefix(body[1:], `\-`)
				hi, body = r, body[1+k:]
			}
		}
		s.wide = s.wide || hi > unicode.MaxASCII
		s.letter = s.letter || holdsLetter(lo, hi)
	}
	return s
}

// member is one member of a set as it is written: a class, a character named by its number, another escape, or a
// character as it is.
var member = regexp.MustCompile(`^(?:\\(?:([wWdDsS])|x([0-9A-Fa-f]{2})|u([0-9A-Fa-f]{4})|([0-7]{1,3})|((?s:.)))|((?s:.)))`)

// setMember is the member that starts body and its length: a class by its letter, or else the character r.
func setMember(body string) (r rune, class byte, n int) {
	m := member.FindStringSubmatch(body)
	n = len(m[0])
	switch {
	case m[1] != "":
		return 0, m[1][0], n
	case m[2]+m[3] != "":
		return number(m[2]+m[3], 16), 0, n
	case m[4] != "":
		return number(m[4], 8), 0, n
	case m[5] != "":
		r, _ = utf8.DecodeRuneInString(m[5])
		if i := strings.IndexRune("btnvfr", r); i >= 0 {
			r = rune("\b\t\n\v\f\r"[i])
		}
		return r, 0, n
	}
	r, _ = utf8.DecodeRuneInString(m[6])
	return r, 0, n
}

// number is the character digits name in base. member has let through nothing that does not parse.
func number(digits string, base int) rune {
	n, err := strconv.ParseInt(digits, base, 32)
	if err != nil {
		return unicode.ReplacementChar
	}
	return rune(n)
}

// holdsLetter is whether the range lo to hi holds a letter. A range that reaches outside ASCII is taken to.
func holdsLetter(lo, hi rune) bool {
	if lo <= 'Z' && hi >= 'A' || lo <= 'z' && hi >= 'a' {
		return true
	}
	return hi > unicode.MaxASCII && (lo != hi || unicode.IsLetter(lo))
}

// balancing is the start of a balancing group.
var balancing = regexp.MustCompile(`^\(\?[<'][^>'=!()]*-`)

// textAnchor is whether the expression holds an anchor of the text it is matched against, as \A and \z are.
func textAnchor(expr string, opts regexp2.RegexOptions) (bool, error) {
	tree, err := syntax.Parse(expr, syntax.RegexOptions(opts))
	if err != nil {
		return false, fmt.Errorf("parse: %w", err)
	}
	// regexp2 shows its tree as text alone: a node a line, its kind first.
	for node := range strings.SplitSeq(tree.Dump(), "\n") {
		kind := strings.TrimSpace(node)
		if i := strings.IndexAny(kind, "-("); i >= 0 {
			kind = kind[:i]
		}
		switch kind {
		case "Bol", "Eol", "Beginning", "Start", "EndZ", "End":
			return true, nil
		}
	}
	return false, nil
}

// writeEdges is src with each \b and \B outside a set written as b and notB.
func writeEdges(src, b, notB string) string {
	var out strings.Builder
	inSet := false
	for i := 0; i < len(src); i++ {
		switch ch := src[i]; {
		case ch == '\\' && i+1 < len(src):
			i++
			switch {
			case !inSet && src[i] == 'b':
				out.WriteString(b)
			case !inSet && src[i] == 'B':
				out.WriteString(notB)
			default:
				out.WriteByte(ch)
				out.WriteByte(src[i])
			}
			continue
		case ch == '[':
			inSet = true
		case ch == ']':
			inSet = false
		}
		out.WriteByte(src[i])
	}
	return out.String()
}
