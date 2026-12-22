package leak

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/dlclark/regexp2"
)

// The shared check reads a word as ASCII letters, digits and _. regexp2 in ECMAScript mode reads \w so, and \b by
// Unicode letters, so \b and \B are written out before an expression is compiled.
const (
	word    = `[0-9A-Z_a-z]`
	edge    = `(?-i:(?<=` + word + `)(?!` + word + `)|(?<!` + word + `)(?=` + word + `))`
	notEdge = `(?-i:(?<=` + word + `)(?=` + word + `)|(?<!` + word + `)(?!` + word + `))`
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

// jsEdges is src with each \b and \B outside a set written out. An expression that holds a character outside ASCII,
// which only a line of the names list does, is left as written: by ASCII word edges a name that starts or ends with
// such a letter would never be found.
func jsEdges(src string) string {
	if strings.IndexFunc(src, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		return src
	}
	var out strings.Builder
	inSet := false
	for i := 0; i < len(src); i++ {
		switch ch := src[i]; {
		case ch == '\\' && i+1 < len(src):
			i++
			switch {
			case !inSet && src[i] == 'b':
				out.WriteString(edge)
			case !inSet && src[i] == 'B':
				out.WriteString(notEdge)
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
	return bothCases.ReplaceAllString(out.String(), "(?-i:$0)")
}
