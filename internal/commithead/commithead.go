// Package commithead reads the headers of a stored commit, for the checks that read what a push publishes.
package commithead

import (
	"bytes"
	"regexp"
	"strings"
)

// Header is one header of a stored commit: its name, its number among all the commit's headers from 1, and its
// text, which is the name's line and each line that continues it, without the space that marks a continuation.
type Header struct {
	Name   string
	Number int
	Text   string
}

// word is a header's name that can be printed as it is.
var word = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)

// Plain says whether a header's name can be printed as it is.
func Plain(name string) bool { return word.MatchString(name) }

// Of is every header of the commit obj past its leading tree and parent lines. Only a tree and parents written
// as git writes them, ahead of everything else, are left out: they hold an object's name and nothing more.
func Of(obj []byte) []Header {
	head, _, _ := bytes.Cut(obj, []byte("\n\n"))
	var all []Header
	for line := range strings.SplitSeq(strings.TrimSuffix(string(head), "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, " "); ok && len(all) > 0 {
			all[len(all)-1].Text += "\n" + rest
			continue
		}
		name, _, _ := strings.Cut(line, " ")
		all = append(all, Header{name, len(all) + 1, line})
	}
	skip := 0
	for ; skip < len(all); skip++ {
		want := "parent "
		if skip == 0 {
			want = "tree "
		}
		if id, ok := strings.CutPrefix(all[skip].Text, want); !ok || !objectID(id) {
			break
		}
	}
	return all[skip:]
}

// objectID is whether s is an object's full id: 40 or 64 lower-case hex digits.
func objectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}
