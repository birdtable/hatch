package leak

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// header is one header of a stored commit: its name, its number among all the commit's headers from 1, and its
// text, which is the name's line and each line that continues it, without the space that marks a continuation.
type header struct {
	name   string
	number int
	text   string
}

// headers is every header of the commit obj past its leading tree and parent lines. Only a tree and parents written
// as git writes them, ahead of everything else, are left out: they hold an object's name and nothing more.
func headers(obj []byte) []header {
	head, _, _ := bytes.Cut(obj, []byte("\n\n"))
	var all []header
	for line := range strings.SplitSeq(strings.TrimSuffix(string(head), "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, " "); ok && len(all) > 0 {
			all[len(all)-1].text += "\n" + rest
			continue
		}
		name, _, _ := strings.Cut(line, " ")
		all = append(all, header{name, len(all) + 1, line})
	}
	skip := 0
	for ; skip < len(all); skip++ {
		want := "parent "
		if skip == 0 {
			want = "tree "
		}
		if id, ok := strings.CutPrefix(all[skip].text, want); !ok || !full(id) {
			break
		}
	}
	return all[skip:]
}

// headerWord is a header's name that can be printed as it is.
var headerWord = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)

// headerHits reads each header of the commit id, its stored bytes obj, against classes. read is what the log's own
// reading of the author and the committer already found, by header name: the stored line is read as well, since it
// can hold more than the name and the address, and what both find is said once.
func (r *runner) headerHits(classes []class, id string, obj []byte, read map[string]map[string]bool) ([]string, error) {
	var found []string
	seen := map[string]bool{}
	for _, h := range headers(obj) {
		hits, err := scan(classes, h.text)
		if err != nil {
			return nil, err
		}
		signed := headerSignature(h)
		hits = slices.DeleteFunc(hits, func(x hit) bool { return chance(x.cls, signed[x.line]) })
		// Only a header with a hit is named, so only its name is asked about.
		if len(hits) == 0 {
			seen[h.name] = true
			continue
		}
		hide, err := r.hidden(h.name)
		if err != nil {
			return nil, err
		}
		place := h.name
		if hide || !headerWord.MatchString(h.name) {
			place = strconv.Itoa(h.number)
		}
		// The log reads the first line of a name only.
		var known map[string]bool
		if !seen[h.name] {
			known = read[h.name]
		}
		seen[h.name] = true
		for _, x := range hits {
			if x.line == 1 && known[x.cls.what] {
				continue
			}
			found = append(found, fmt.Sprintf("commit %s, header %s line %d: %s", id, place, x.line, x.cls.what))
		}
	}
	return found, nil
}
