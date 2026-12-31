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
	"github.com/birdtable/hatch/internal/oscode/fall"
)

// module is what Judge was asked to read.
type module struct {
	dir               string
	environ, patterns []string
	// tags are the build tags the project names beside those of each system.
	tags []string
}

// found is what one reading of a module said against the decisions.
type found struct {
	counts map[refusal]int
	// reported counts the uses that are named and are not red.
	reported map[refusal]int
	// judged are the files whose lines in a list this reading can speak for.
	judged map[string]bool
	// open are the identifiers with no decision, each with why it differs.
	open    map[string]string
	version string
	differ  int
	census  *census.Census
	// redAlready says what was refused without the project's bans.
	redAlready func(k fall.Key) bool
}

// refusal is a line of stdout without its count.
type refusal struct{ file, id, why string }

// judge is Judge against ds.
func judge(ctx context.Context, m module, ds map[string]decision, stdout, stderr io.Writer) (int, error) {
	f, err := find(ctx, m, ds, stderr)
	if err != nil {
		return 0, err
	}
	refused, err := list(f.counts, stdout)
	if err != nil {
		return 0, err
	}
	f.sum(refused, stderr)
	return refused, nil
}

// find reads m and holds what it uses against ds.
func find(ctx context.Context, m module, ds map[string]decision, stderr io.Writer) (*found, error) {
	c, version, err := census.OfDir(ctx, m.dir)
	if err != nil {
		return nil, fmt.Errorf("census: %w", err)
	}
	r, err := read(ctx, m.dir, m.environ, systems(c.Ports), m.patterns, m.tags)
	if err != nil {
		return nil, err
	}
	f := &found{judged: map[string]bool{}, open: undecided(c, ds), version: version, differ: len(c.Differ), census: c}
	var met map[string]bool
	f.counts, f.reported, met = refusals(r.uses, ds, f.open, version, stderr)
	for _, file := range r.files {
		f.judged[file] = true
	}
	for _, file := range r.unread {
		say(stderr, "%s: not read: no load builds it", file)
		if wholeModule(m.patterns) {
			f.counts[refusal{file, "unread", "not read: no load builds it, so it has not passed"}]++
			f.judged[file] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(f.open)) {
		if !met[name] {
			say(stderr, "undecided at %s, not used here: %s (%s)", version, name, f.open[name])
		}
	}
	return f, nil
}

// unmet are those of bans that no use met and that are no name the census holds: each may be misspelt,
// and then bans nothing.
func (f *found) unmet(bans map[string]decision) []string {
	return slices.DeleteFunc(stale(f.census, bans, ""), func(name string) bool {
		for k := range f.counts {
			path, _ := census.Split(k.id)
			if k.id == name || path+".*" == name {
				return true
			}
		}
		return false
	})
}

// sum says the totals, refused being the uses that stand.
func (f *found) sum(refused int, stderr io.Writer) {
	say(stderr, "calls: %d uses refused in %d lines; %d identifiers differ by system, %d undecided",
		refused, len(f.counts), f.differ, len(f.open))
	reported := 0
	for _, n := range f.reported {
		reported += n
	}
	say(stderr, "calls: %d uses reported in %d lines, not red until a tag covers them", reported, len(f.reported))
}

// refusals counts the uses that are banned or undecided, and apart from them those that are only
// reported, saying each, and names the undecided identifiers it met.
func refusals(uses []use, ds map[string]decision, open map[string]string, version string, stderr io.Writer) (red, reported map[refusal]int, met map[string]bool) {
	slices.SortFunc(uses, func(a, b use) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line), strings.Compare(a.id, b.id))
	})
	red, reported, met = map[refusal]int{}, map[refusal]int{}, map[string]bool{}
	for _, u := range uses {
		path, _ := census.Split(u.id)
		d := cmp.Or(ds[u.id], ds[path+".*"])
		why, counts := "", red
		inTest := strings.HasSuffix(u.file, "_test.go")
		switch {
		case d.kind == banInTests && inTest:
			why = "banned in a test file: " + d.text
		case d.kind == banInTests && d.elsewhereRed:
			why = "banned: " + d.elsewhere
		case d.kind == banInTests:
			why, counts = "reported, not red, outside a test file: "+d.elsewhere, reported
		case d.kind == report:
			why, counts = "reported, not red: "+d.text, reported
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
	return red, reported, met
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
