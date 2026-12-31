package words

import (
	"bytes"
	"strings"
)

// scanGolden reads a golden file line by line for the paths and variables a system has, kinds D and
// E: the text a test holds its output to is what one system printed.
func scanGolden(table []word, rel string, src []byte) []hit {
	var out []hit
	n := 0
	for l := range bytes.Lines(src) {
		n++
		line := strings.TrimSpace(string(l))
		parts := []string{line}
		for f := range strings.FieldsSeq(line) {
			// A word of prose that is a variable's name, as SHELL in a usage line, is none.
			if strings.ContainsAny(f, "=$%/") {
				parts = append(parts, strings.Trim(f, "\"'`,;()[]"))
			}
		}
		for _, w := range table {
			if (w.kind != "D" && w.kind != "E") || !w.texts() {
				continue
			}
			for _, p := range parts {
				if w.re.MatchString(p) {
					out = append(out, hit{rel, n, w.id, p})
					break
				}
			}
		}
	}
	return out
}
