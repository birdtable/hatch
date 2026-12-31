package oscalls

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/birdtable/hatch/internal/census"
)

// Judge is the calls half: it reads the packages of the module at dir that patterns match, under
// environ, against the decisions, and returns how many uses are refused. An error is a module that
// could not be read, which has passed nothing.
//
// stdout has a line for each file and identifier that is refused, four fields split by tabs: the
// file, the identifier, how often the file uses it, and why it is refused. A file is named from the
// repository's root. A file no load read has not passed: on the whole module, the pattern ./... , it
// has a line of its own, with the identifier "unread" and the count 1; on part of it, it is only
// named. stderr names each refused use by file and line, the files not read, the undecided
// identifiers nothing here uses, and the counts.
func Judge(ctx context.Context, dir string, environ, patterns []string, stdout, stderr io.Writer) (int, error) {
	ds, err := parse(calls)
	if err != nil {
		return 0, err
	}
	return judge(ctx, module{dir, environ, patterns}, ds, stdout, stderr)
}

// module is what Judge was asked to read.
type module struct {
	dir               string
	environ, patterns []string
}

// refusal is a line of stdout without its count.
type refusal struct{ file, id, why string }

// judge is Judge against ds.
func judge(ctx context.Context, m module, ds map[string]decision, stdout, stderr io.Writer) (int, error) {
	c, version, err := census.OfDir(ctx, m.dir)
	if err != nil {
		return 0, fmt.Errorf("census: %w", err)
	}
	r, err := read(ctx, m.dir, m.environ, systems(c.Ports), m.patterns)
	if err != nil {
		return 0, err
	}
	open := undecided(c, ds)
	counts, met := refusals(r.uses, ds, open, version, stderr)
	for _, f := range r.unread {
		say(stderr, "%s: not read: no load builds it", f)
		if wholeModule(m.patterns) {
			counts[refusal{f, "unread", "not read: no load builds it, so it has not passed"}]++
		}
	}
	refused, err := list(counts, stdout)
	if err != nil {
		return 0, err
	}
	for _, name := range slices.Sorted(maps.Keys(open)) {
		if !met[name] {
			say(stderr, "undecided at %s, not used here: %s (%s)", version, name, open[name])
		}
	}
	say(stderr, "calls: %d uses refused in %d lines; %d identifiers differ by system, %d undecided",
		refused, len(counts), len(c.Differ), len(open))
	return refused, nil
}

// refusals counts the uses that are banned or undecided, saying each, and names the undecided
// identifiers it met.
func refusals(uses []use, ds map[string]decision, open map[string]string, version string, stderr io.Writer) (map[refusal]int, map[string]bool) {
	slices.SortFunc(uses, func(a, b use) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line), strings.Compare(a.id, b.id))
	})
	counts, met := map[refusal]int{}, map[string]bool{}
	for _, u := range uses {
		path, _ := census.Split(u.id)
		d := cmp.Or(ds[u.id], ds[path+".*"])
		why := ""
		switch {
		case d.kind == ban:
			why = "banned: " + d.text
		case open[u.id] != "":
			why, met[u.id] = "undecided at "+version+": "+open[u.id], true
		default:
			continue
		}
		counts[refusal{u.file, u.id, why}]++
		say(stderr, "%s:%d: %s: %s", u.file, u.line, u.id, why)
	}
	return counts, met
}

// list writes the lines of counts in order of file and identifier, and returns their sum.
func list(counts map[refusal]int, stdout io.Writer) (int, error) {
	refused := 0
	for _, k := range slices.SortedFunc(maps.Keys(counts), func(a, b refusal) int {
		return cmp.Or(strings.Compare(a.file, b.file), strings.Compare(a.id, b.id))
	}) {
		refused += counts[k]
		if _, err := fmt.Fprintf(stdout, "%s\t%s\t%d\t%s\n", k.file, k.id, counts[k], k.why); err != nil {
			return 0, fmt.Errorf("writing the refused uses: %w", err)
		}
	}
	return refused, nil
}

// say writes one line of the report.
func say(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, format+"\n", a...) //nolint:errcheck // a report line that cannot be written has nowhere else to go
}

// systems is the first port of each GOOS of ports: what differs is asked by system, not by
// architecture.
func systems(ports []census.Port) []census.Port {
	var out []census.Port
	for _, p := range ports {
		if !slices.ContainsFunc(out, func(q census.Port) bool { return q.GOOS == p.GOOS }) {
			out = append(out, p)
		}
	}
	return out
}
