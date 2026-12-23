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
	var out strings.Builder
	var closed []bool // per open group, whether an anchor in it is refused
	var inSet, anchored, refused bool
	for i := 0; i < len(src); i++ {
		ch, rest := src[i], src[i:]
		shut := len(closed) > 0 && closed[len(closed)-1]
		switch {
		case ch == '\\' && i+1 < len(src):
			i++
			switch next := src[i]; {
			case !inSet && next == 'b':
				out.WriteString(listEdge)
			case !inSet && next == 'B':
				out.WriteString(listNotEdge)
			default:
				backRef := !inSet && (next >= '1' && next <= '9' || strings.HasPrefix(rest, `\k<`) || strings.HasPrefix(rest, `\k'`))
				refused = refused || next == 'c' || backRef
				out.WriteString(rest[:2])
			}
			continue
		case inSet:
			refused = refused || ch == '['
			inSet = ch != ']'
		case ch == '[':
			inSet = true
		case strings.HasPrefix(rest, "(?#"):
			// A comment is copied as it is, to its first ).
			n := strings.IndexByte(rest, ')') + 1
			if n == 0 {
				n = len(rest)
			}
			out.WriteString(rest[:n])
			i += n - 1
			continue
		case ch == '(':
			conditional := strings.HasPrefix(rest, "(?(")
			refused = refused || conditional || balancing.MatchString(rest)
			closed = append(closed, shut || conditional || strings.HasPrefix(rest, "(?!") ||
				strings.HasPrefix(rest, "(?<!") || strings.HasPrefix(rest, "(?>"))
		case ch == ')' && len(closed) > 0:
			closed = closed[:len(closed)-1]
		case ch == '^' || ch == '$':
			anchored = true
			refused = refused || shut
			if ch == '^' {
				out.WriteString(noWordBefore)
			} else {
				out.WriteString(noWordAfter)
			}
			continue
		}
		out.WriteByte(ch)
	}
	return out.String(), !anchored || !refused
}

// balancing is the start of a balancing group.
var balancing = regexp.MustCompile(`^\(\?[<'][0-9A-Z_a-z]*-`)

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
