package words

import (
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// builtinWords is the table that holds for every Go project.
//
//go:embed words.txt
var builtinWords []byte

// The matches that are asked of something other than a string's text.
const (
	matchImport   = "import"
	matchSelector = "selector"
	matchName     = "name"
	matchCompared = "compared"
	matchMode     = "mode"
	matchOctal    = "octal"
	matchFile     = "file"
	matchBuild    = "build"
	matchError    = "error"
	matchSlashed  = "slashed"
	matchConvert  = "convert"
	matchPath     = "unescaped"
)

// sinceLine starts the built-in rows that came in one release of hatch.
const sinceLine = "since "

// A word is a row of the table.
type word struct {
	id, kind string
	word     string
	match    string
	home     []string // the folders where naming it is no hit
	why, use string
	since    string         // the hatch release it came in, "" for a project's row
	re       *regexp.Regexp // nil for a match the syntax tree answers
}

// texts is whether the row's pattern is asked of the strings a file holds.
func (w word) texts() bool {
	return w.re != nil && w.match != matchFile && w.match != matchBuild && w.match != matchError
}

// holds is whether v holds what the row's pattern asks for. An unescaped row passes over a value
// that is an escape spelled out, such as a\tb or \\x1b, which is no path. A value that starts with
// two backslashes and has more further on is a share, whatever its letters.
func (w word) holds(v string) bool {
	return w.re.MatchString(v) && (w.match != matchPath || !escapes(v))
}

var (
	backslashes = regexp.MustCompile(`\\+`)
	// an escape a string is written with. A letter that is also a common first letter of a folder
	// counts only where no other letter follows it.
	escape   = regexp.MustCompile(`^([nrt]|[abfv]($|[^A-Za-z])|x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|U[0-9A-Fa-f]{8}|[0-7]{3}|["'/])`)
	suffixed = regexp.MustCompile(`[^\\/]\.[A-Za-z][A-Za-z0-9]*$`)
)

// escapes is whether every backslash of v starts an escape and v names no file with a suffix.
func escapes(v string) bool {
	if suffixed.MatchString(v) {
		return false
	}
	runs := backslashes.FindAllStringIndex(v, -1)
	if len(runs) > 1 && strings.HasPrefix(v, `\\`) {
		return false
	}
	for _, at := range runs {
		if !escape.MatchString(v[at[1]:]) {
			return false
		}
	}
	return true
}

// table reads the rows of each text in turn: the built-in one, then the project's. A row that is not
// whole, an id given twice and a match it does not know are errors, never a row passed over.
func table(texts ...[]byte) ([]word, error) {
	var out []word
	seen := map[string]bool{}
	for i, text := range texts {
		since := ""
		err := lines(text, func(l string) error {
			if v, ok := strings.CutPrefix(l, sinceLine); ok {
				// A project's row under a release of hatch would be open at every move of the pin.
				if i > 0 {
					return errors.New("is a since line, which a project's file does not have")
				}
				since = v
				return nil
			}
			w, err := row(l, since)
			if err != nil {
				return err
			}
			if seen[w.id] {
				return errors.New("gives an id a second time")
			}
			seen[w.id] = true
			out = append(out, w)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// row reads one row of a table, under the release its since line names.
func row(l, since string) (word, error) {
	f := strings.Split(l, " | ")
	if len(f) == 3 && f[0] == "tool" && !slices.Contains(f, "") {
		return word{id: ownTool + f[1], word: f[1], match: ownTool, why: f[2], since: since}, nil
	}
	if len(f) != 7 || slices.Contains(f, "") {
		return word{}, errors.New(`is not "id | kind | word | match | home | why | instead"`)
	}
	w := word{id: f[0], kind: f[1], word: f[2], match: f[3], why: f[5], use: f[6], since: since}
	if f[4] != "-" {
		w.home = strings.Split(f[4], ",")
	}
	if w.match == matchHome {
		if len(strings.Fields(w.word)) != 2 {
			return word{}, errors.New(`matches as home, whose word is "SET TWIN"`)
		}
		return w, nil
	}
	re, err := pattern(w.match, w.word)
	w.re = re
	return w, err
}

// lines hands each row of text to read, # comments and blank lines left out, and names the line of an
// error.
func lines(text []byte, read func(string) error) error {
	for i, l := range strings.Split(string(text), "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if err := read(l); err != nil {
			return fmt.Errorf("line %d %w: %s", i+1, err, l)
		}
	}
	return nil
}

// compile is regexp.Compile, with the error said to be a row's.
func compile(expr string) (*regexp.Regexp, error) {
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("has a pattern that does not compile: %w", err)
	}
	return re, nil
}

// pattern is the pattern of a string that holds text as match says, nil for a match the syntax tree
// answers.
func pattern(match, text string) (*regexp.Regexp, error) {
	q := regexp.QuoteMeta(text)
	name, fold := q, ""
	switch match {
	case "rooted":
		return compile(`(^|[^A-Za-z0-9_.\-/])` + q + `(/|$|[^A-Za-z0-9_.\-])`)
	case "first":
		return compile(`^` + q + `(\.exe)?($|\s)`)
	case "first-any":
		return compile(`(?i)^` + q + `(\.exe)?($|\s)`)
	case "env", "env-any", "envs":
		if match == "env-any" {
			fold = `(?i)`
		}
		if match == "envs" {
			name = q + `[A-Z_]*`
		}
		return compile(fold + `^` + name + `($|=)|\$\{?` + name + `\b|%` + name + `%`)
	case matchError:
		return compile(`(?i)` + q)
	case "suffix":
		return compile(`(?i)` + q + `$`)
	case "text", matchPath:
		return compile(text)
	case matchFile, matchBuild:
		return compile(`^(?:` + text + `)$`)
	case matchImport, matchSelector, matchName, matchCompared, matchMode, matchOctal, matchSlashed, matchConvert, matchOutput:
		return nil, nil //nolint:nilnil // no pattern is the answer, not a missing one
	}
	return nil, fmt.Errorf("has %q, which is no way to match", match)
}
