package secrets

import (
	"errors"
	"regexp"
	"strings"
)

// useDefaultLine is the one setting the [extend] table of a held rules file may hold.
var useDefaultLine = regexp.MustCompile(`^useDefault[ \t]*=[ \t]*(true|false)$`)

// escapes begin a TOML escape that spells a letter by its number, so a key written with one need not hold its word.
var escapes = []string{`\u`, `\U`, `\x`}

// NoExtendPath is why a rules file is refused as the scan's config, or nil. gitleaks reads another file where
// [extend] names a path, one nobody holds to the rules scanned with. There is no TOML parser here, so it refuses by the
// text, and more than it must: outside comment lines, the word extend in any letter case, but for a line that is
// exactly [extend] over nothing but blank lines, comments and useDefault up to the next line that begins a
// table, and any \u, \U or \x. A file that trips this in a description or a pattern is reworded.
func NoExtendPath(body []byte) error {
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

var (
	// extendKey is the start of a line that sets [extend]'s path from the top
	// table, dotted or inline, and tableKey one that sets it inside [extend].
	extendKey = regexp.MustCompile(`(?i)^["']?extend["']?[ \t]*(\.[ \t]*|=[ \t]*\{(?:.*,)?[ \t]*)["']?path["']?[ \t]*=[ \t]*`)
	tableKey  = regexp.MustCompile(`(?i)^["']?path["']?[ \t]*=[ \t]*`)
	// extendHeader is the [extend] table's own line.
	extendHeader = regexp.MustCompile(`(?i)^\[[ \t]*["']?extend["']?[ \t]*\][ \t]*(#.*)?$`)
	// oneString is a TOML string closed on its line: literal, or basic with no
	// escape but a doubled backslash.
	oneString = regexp.MustCompile(`^(?:'''(.*?)'''|"""((?:[^"\\]|\\\\)*?)"""|'([^']*)'|"((?:[^"\\]|\\\\)*)")`)
)

// escaped is a double-quoted TOML string that holds an escape which spells a
// letter by its number. It is a key where = or . follows it, or ] on a table's line.
const escaped = `"(?:[^"\\]|\\.)*?\\[uUx](?:[^"\\]|\\.)*"[ \t]*`

var (
	escapedKey   = regexp.MustCompile(escaped + `[=.]`)
	escapedTable = regexp.MustCompile(`^\[.*` + escaped + `[\].]`)
)

// extendPath is the path body's [extend] names, or "". It reads the text, as
// there is no TOML parser here, and is for a file the caller wrote, not one a
// change under scan can touch. A path written some other way, or any key spelled
// with an escape, is an error.
func extendPath(body []byte) (string, error) {
	top, inExtend := true, false
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r", "\n"), "\n") {
		text := strings.TrimSpace(line)
		if !strings.HasPrefix(text, "#") && (escapedKey.MatchString(text) || escapedTable.MatchString(text)) {
			return "", errors.New(`a key in it is spelled with \u, \U or \x, so what its [extend] names cannot be read here: write the character itself`)
		}
		if strings.HasPrefix(text, "[") {
			top, inExtend = false, extendHeader.MatchString(text)
			continue
		}
		var key string
		switch {
		case inExtend:
			key = tableKey.FindString(text)
		case top:
			key = extendKey.FindString(text)
		}
		if key == "" {
			continue
		}
		m := oneString.FindStringSubmatch(text[len(key):])
		if m == nil {
			return "", errors.New("the path its [extend] names cannot be read here: write it as a plain quoted string on one line")
		}
		return m[1] + strings.ReplaceAll(m[2], `\\`, `\`) + m[3] + strings.ReplaceAll(m[4], `\\`, `\`), nil
	}
	return "", nil
}
