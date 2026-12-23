package leak

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dlclark/regexp2"
)

// loadNames reads the private-names list at path into classes: one regular expression a line, # comments and
// blank lines ignored, matched without case, as the fleet's names.mjs reads it. The path is absolute and
// clean, and the file lies outside the work tree at top, in any spelling. An unreadable list, a line that does
// not compile, a line listEdges does not read or refuses, a line with another anchor of the text, a line that
// matches the empty text and a list of no entry are errors, and then nothing was checked. Nothing of an entry is in an error: a
// line is named by its number alone.
func loadNames(path, top string) ([]class, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("the names list is named by an absolute, clean path")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, errors.New("the names list cannot be read")
	}
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return nil, errors.New("the work tree cannot be resolved")
	}
	if rel, err := filepath.Rel(realTop, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("the names list lies inside the work tree")
	}
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("the names list is not a regular file")
	}
	text, err := os.ReadFile(real)
	if err != nil {
		return nil, errors.New("the names list cannot be read")
	}
	return parseNames(string(text))
}

// parseNames turns a list's text into classes.
func parseNames(text string) ([]class, error) {
	var out []class
	for i, raw := range strings.Split(text, "\n") {
		l := strings.TrimSpace(raw)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		opts := regexp2.RegexOptions(regexp2.ECMAScript | regexp2.IgnoreCase)
		re, err := compileName(l, opts)
		if err != nil {
			return nil, fmt.Errorf("line %d of the names list %w", i+1, err)
		}
		out = append(out, class{name: "name", what: "a name on the private list", src: l, re: re, opts: opts, codes: true})
	}
	if len(out) == 0 {
		return nil, errors.New("the names list holds no entry, so nothing was checked")
	}
	return out, nil
}

// compileName compiles one line of the names list. No error of it holds anything of the line.
func compileName(line string, opts regexp2.RegexOptions) (*regexp2.Regexp, error) {
	unreadable := errors.New("is not a regular expression this check can read")
	expr, unread, ok := listEdges(line)
	if unread != "" {
		return nil, errors.New(unread)
	}
	re, err := regexp2.Compile(expr, opts)
	if err != nil {
		return nil, unreadable
	}
	anchor, err := textAnchor(expr, opts)
	if err != nil {
		return nil, unreadable
	}
	if !ok || anchor {
		return nil, errors.New("has an anchor this check cannot read")
	}
	re.MatchTimeout = matchTimeout
	if empty, err := re.MatchString(""); err != nil || empty {
		return nil, errors.New("matches the empty text")
	}
	return re, nil
}
