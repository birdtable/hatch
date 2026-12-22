package leak

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/birdtable/hatch/internal/commithead"
)

// headerHits reads each header of the commit id, its stored bytes obj, against classes. read is what the log's own
// reading of the author and the committer already found, by header name: the stored line is read as well, since it
// can hold more than the name and the address, and what both find is said once.
func (r *runner) headerHits(classes []class, id string, obj []byte, read map[string]map[string]bool) ([]string, error) {
	var found []string
	seen := map[string]bool{}
	for _, h := range commithead.Of(obj) {
		hits, err := scan(classes, h.Text)
		if err != nil {
			return nil, err
		}
		signed := headerSignature(h)
		hits = slices.DeleteFunc(hits, func(x hit) bool { return chance(x.cls, signed[x.line]) })
		// Only a header with a hit is named, so only its name is asked about.
		if len(hits) == 0 {
			seen[h.Name] = true
			continue
		}
		hide, err := r.hidden(h.Name)
		if err != nil {
			return nil, err
		}
		place := h.Name
		if hide || !commithead.Plain(h.Name) {
			place = strconv.Itoa(h.Number)
		}
		// The log reads the first line of a name only.
		var known map[string]bool
		if !seen[h.Name] {
			known = read[h.Name]
		}
		seen[h.Name] = true
		for _, x := range hits {
			if x.line == 1 && known[x.cls.what] {
				continue
			}
			found = append(found, fmt.Sprintf("commit %s, header %s line %d: %s", id, place, x.line, x.cls.what))
		}
	}
	return found, nil
}
