package names

import (
	"strings"

	"github.com/birdtable/hatch/namelist"
)

// mask is what a finding prints in place of a name.
const mask = "<name>"

// masked is text with each match written as <name>, so a finding says where a
// name is and never the name.
func masked(text string, ms []namelist.Match) string {
	var b strings.Builder
	at := 0
	for _, m := range ms {
		if m.Start < at {
			at = max(at, m.End)
			continue
		}
		b.WriteString(text[at:m.Start] + mask)
		at = m.End
	}
	b.WriteString(text[at:])
	return b.String()
}

// lineOf is the line, from 1, that the byte at offset lies on.
func lineOf(text string, offset int) int { return strings.Count(text[:offset], "\n") + 1 }
