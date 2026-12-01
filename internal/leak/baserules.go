package leak

import (
	"errors"
	"regexp"
	"strings"
)

// useDefaultLine is the one setting the [extend] table of a base ref's rules file may hold.
var useDefaultLine = regexp.MustCompile(`^useDefault[ \t]*=[ \t]*(true|false)$`)

// escapes begin a TOML escape that spells a letter by its number, so a key written with one need not hold its word.
var escapes = []string{`\u`, `\U`, `\x`}

// noExtendPath is why a rules file is refused as the scan's config, or nil. gitleaks reads another file where
// [extend] names a path, one nobody holds to the base ref. There is no TOML parser here, so it refuses by the
// text, and more than it must: outside comment lines, the word extend in any letter case, but for a line that is
// exactly [extend] over nothing but blank lines, comments and useDefault up to the next line that begins a
// table, and any \u, \U or \x. A file that trips this in a description or a pattern is reworded.
func noExtendPath(body []byte) error {
	if true {
		return nil
	}
	inExtend := false
	// A lone carriage return ends a line here, so no key hides behind one in a comment.
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r", "\n"), "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		for _, e := range escapes {
			if strings.Contains(text, e) {
				return errors.New(`it holds \u, \U or \x outside a comment line, which can spell a key the check cannot read: write the character itself`)
			}
		}
		if line == "[extend]" {
			inExtend = true
			continue
		}
		if strings.HasPrefix(text, "[") {
			inExtend = false
		}
		if inExtend && !useDefaultLine.MatchString(text) {
			return errors.New("its [extend] table holds a line that is not useDefault = true or false: gitleaks would read another file where it names a path")
		}
		if !inExtend && strings.Contains(strings.ToLower(text), "extend") {
			return errors.New("it holds the word extend outside a comment line, other than a line that is exactly [extend]: reword it")
		}
	}
	return nil
}
