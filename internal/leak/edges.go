package leak

import (
	"fmt"
	"regexp"
	"strings"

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
// ok is false for a line that has a ^ or a $ and also: one of them in a negative lookaround, an atomic group or a
// conditional; a part that reads a group elsewhere (a back reference, a conditional, a balancing group); or syntax
// this reading does not follow (a control escape, a [ inside a set).
func listEdges(src string) (expr string, ok bool) {
	var l listLine
	for i := 0; i < len(src); {
		i += l.read(src[i:])
	}
	return l.out.String(), !l.anchored || !l.refused
}

// listLine is what listEdges holds as it reads a line.
type listLine struct {
	out                      strings.Builder
	closed                   []bool // per open group, whether an anchor in it is refused
	inSet, anchored, refused bool
}

// read reads the part that starts rest and returns its length.
func (l *listLine) read(rest string) int {
	switch ch := rest[0]; {
	case ch == '\\' && len(rest) > 1:
		return l.escape(rest)
	case l.inSet:
		l.refused = l.refused || ch == '['
		l.inSet = ch != ']'
	case ch == '[':
		l.inSet = true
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

// escape reads the escape that starts rest.
func (l *listLine) escape(rest string) int {
	switch next := rest[1]; {
	case !l.inSet && next == 'b':
		l.out.WriteString(listEdge)
	case !l.inSet && next == 'B':
		l.out.WriteString(listNotEdge)
	default:
		backRef := !l.inSet && (next >= '1' && next <= '9' || strings.HasPrefix(rest, `\k<`) || strings.HasPrefix(rest, `\k'`))
		l.refused = l.refused || next == 'c' || backRef
		l.out.WriteString(rest[:2])
	}
	return 2
}

// open reads the start of the group, or the comment, that starts rest.
func (l *listLine) open(rest string) int {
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
