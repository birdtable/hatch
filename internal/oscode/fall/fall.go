// Package fall is the falling list of hatch oscode: the places a project is spared while it mends them.
// A line is four fields split by tabs: file (with /), id, count, reason. The count is exact, and the
// list is held to the merge base, so it only falls. Each half of the command keeps a file of its own.
//
// Built on: internal/gitrun.
// Adds: the list's reader and writer, the exact counts, and the merge-base check.
// Configured by: the caller: what it found, the files it judged, and which ids may be added.
package fall

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

// A Key is what a line of the list is for.
type Key struct{ File, ID string }

func (k Key) String() string { return k.File + " " + k.ID }

func compare(a, b Key) int {
	if c := strings.Compare(a.File, b.File); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

func sorted[V any](m map[Key]V) []Key { return slices.SortedFunc(maps.Keys(m), compare) }

// A Line is the count a key is spared, and why.
type Line struct {
	Count  int
	Reason string
}

// A List is the lines of a list file.
type List map[Key]Line

// Parse reads a list file. A blank line and a line that starts with # are passed over. A line that
// cannot be read is refused by its number.
func Parse(data []byte) (List, error) {
	out := List{}
	n := 0
	for raw := range strings.Lines(string(data)) {
		n++
		line := strings.TrimRight(raw, "\r\n")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, l, err := parseLine(line)
		if err == nil && out[k].Count > 0 {
			err = errors.New("is a second line for its file and id")
		}
		if err != nil {
			return nil, fmt.Errorf("line %d of the list %w", n, err)
		}
		out[k] = l
	}
	return out, nil
}

func parseLine(line string) (Key, Line, error) {
	f := strings.Split(line, "\t")
	if len(f) != 4 || slices.ContainsFunc(f, func(s string) bool { return strings.TrimSpace(s) == "" }) {
		return Key{}, Line{}, errors.New("is not file, id, count and reason, split by tabs")
	}
	if f[0] != path.Clean(f[0]) || path.IsAbs(f[0]) || strings.Contains(f[0], `\`) {
		return Key{}, Line{}, errors.New("names its file in another form than git's: from the root, with /")
	}
	n, err := strconv.Atoi(f[2])
	if err != nil || n < 1 {
		return Key{}, Line{}, errors.New("has no count above 0")
	}
	return Key{f[0], f[1]}, Line{n, f[3]}, nil
}

// Format is the list as a file: its lines by file and id.
func (l List) Format() []byte {
	var b strings.Builder
	for _, k := range sorted(l) {
		fmt.Fprintf(&b, "%s\t%s\t%d\t%s\n", k.File, k.ID, l[k].Count, l[k].Reason)
	}
	return []byte(b.String())
}

// Hold is what is wrong with found under the list: a count above its line, one below it, and a line
// for a file that is gone or clean. spared is the keys whose hits the list allows; a hit of another
// key is the caller's to report. judged says whether the run can tell what a file holds now: a line of
// a file it did not read, and that is still there, is left alone.
func (l List) Hold(found map[Key]int, judged func(file string) bool) (spared map[Key]bool, problems []string) {
	spared = map[Key]bool{}
	for _, k := range sorted(found) {
		n, line := found[k], l[k].Count
		switch {
		case n <= line:
			spared[k] = true
			// A file the run did not read may hold more than was found in it.
			if n < line && judged(k.File) {
				problems = append(problems, fmt.Sprintf("%s: its line says %d and the file now holds %d: lower the line, so the list only falls", k, line, n))
			}
		case line > 0:
			problems = append(problems, fmt.Sprintf("%s: %d found, and its line allows %d", k, n, line))
		}
	}
	for _, k := range sorted(l) {
		if found[k] == 0 && judged(k.File) {
			problems = append(problems, k.String()+": it has a line and nothing for it to hold: take the line out")
		}
	}
	return spared, problems
}

// A Door says which ids may be added to the list in this change, and why. What makes an id new is each
// half's own to say.
type Door func(id string) (why string, open bool)

func opened(id string, doors []Door) (string, bool) {
	for _, d := range doors {
		if why, open := d(id); open {
			return why, true
		}
	}
	return "", false
}

// Changes are the files the change since the merge base moved, added and removed.
type Changes struct {
	Moved map[string]string // the path now to the path at the merge base, which is gone
	Added []string
	Gone  []string // removed, or moved and changed too much for git to pair
}

// above is whether the folder of from holds, or is, the folder of to.
func above(from, to string) bool {
	d := path.Dir(from)
	return d == "." || path.Dir(to) == d || strings.HasPrefix(path.Dir(to), d+"/")
}

// A counts is a count for each file and id.
type counts map[string]map[string]int

func (c counts) set(k Key, n int) {
	if c[k.File] == nil {
		c[k.File] = map[string]int{}
	}
	c[k.File][k.ID] = n
}

// lostBy is how far each line of the base fell. A moved file's line fell by what its new path did not
// take, which is open to a file split off it, whichever of the two git calls the move.
func lostBy(now, base List, c Changes) counts {
	moved := map[string]string{}
	for to, from := range c.Moved {
		moved[from] = to
	}
	out := counts{}
	for k, was := range base {
		n := was.Count - now[k].Count
		if to, ok := moved[k.File]; ok {
			n -= now[Key{to, k.ID}].Count
		}
		if n > 0 {
			out.set(k, n)
		}
	}
	return out
}

// overBy is how far each line of now is above the base, where no door is open for its id.
func overBy(now, base List, c Changes, doors []Door) counts {
	out := counts{}
	for k, l := range now {
		was := base[k].Count
		if from, ok := c.Moved[k.File]; ok && was == 0 {
			was = base[Key{from, k.ID}].Count
		}
		if _, open := opened(k.ID, doors); l.Count > was && !open {
			out.set(k, l.Count-was)
		}
	}
	return out
}

// Grown is each line of now that base does not allow: a new one, or a higher count. A moved file takes
// its lines along. A file split off another may take what that one file lost, in its folder or below,
// so the two counts together never rise. An id a door is open for may be added.
func Grown(now, base List, c Changes, doors ...Door) []string {
	lost, over := lostBy(now, base, c), overBy(now, base, c, doors)
	for _, f := range slices.Sorted(slices.Values(c.Added)) {
		if over[f] != nil && splitOff(f, over[f], lost, c.Moved) {
			delete(over, f)
		}
	}
	var out []string
	for _, k := range sorted(now) {
		if n := over[k.File][k.ID]; n > 0 {
			out = append(out, fmt.Sprintf("%s: the line allows %d, %d more than the merge base: the list only falls", k, now[k].Count, n))
		}
	}
	return out
}

// splitOff takes what f is over from the one file that lost as much of each id, and says whether one
// did. A split file is in that one's folder or below it, and for a moved one its new folder counts too.
func splitOff(f string, over map[string]int, lost counts, moved map[string]string) bool {
	for _, from := range slices.Sorted(maps.Keys(lost)) {
		covers := above(from, f)
		for to, was := range moved {
			covers = covers || was == from && above(to, f)
		}
		for id, n := range over {
			covers = covers && lost[from][id] >= n
		}
		if !covers {
			continue
		}
		for id, n := range over {
			lost[from][id] -= n
		}
		return true
	}
	return false
}

// Rewrite is the list brought to what was found: lines are lowered and dropped, and follow a moved
// file. A line is added, or raised, only for an id a door is open for, with the door's reason; and
// with first, when there is no list yet, for everything found.
func (l List) Rewrite(found map[Key]int, judged func(string) bool, moved map[string]string, first string, doors ...Door) List {
	out := List{}
	for k, line := range l {
		if !judged(k.File) {
			out[k] = line
		}
	}
	for k, n := range found {
		line, ok := l[k]
		if ok && !judged(k.File) {
			continue // kept as it was, above
		}
		if from, was := moved[k.File]; was && !ok {
			line, ok = l[Key{from, k.ID}]
		}
		why, open := opened(k.ID, doors)
		switch {
		case first != "":
			line = Line{n, first}
		case open && !ok:
			line = Line{n, why}
		case open:
			line.Count = n
		case ok:
			line.Count = min(n, line.Count)
		default:
			continue
		}
		out[k] = line
	}
	return out
}
