package oscalls

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/birdtable/hatch/internal/census"
)

// Run is the calls half: args are its arguments. stdout has a line for each file and identifier that
// is refused, four fields split by tabs: the file, the identifier, how often the file uses it, and
// why it is refused. stderr names each refused use by file and line, the files no system builds, the undecided identifiers nothing here
// uses, and the counts.
//
// The exit code is 0 when nothing is refused, 1 when something is or the module could not be read,
// and 2 for arguments it does not take.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("calls", flag.ContinueOnError)
	set.SetOutput(stderr)
	dir := set.String("C", ".", "the module's `folder`")
	if err := set.Parse(args); err != nil {
		return 2
	}
	patterns := set.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	ds, err := parse(calls)
	refused := 0
	if err == nil {
		refused, err = judge(ctx, *dir, patterns, ds, stdout, stderr)
	}
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "calls: %v\n", err)
		return 1
	case refused > 0:
		return 1
	}
	return 0
}

// judge reads dir's packages against the decisions, prints what it found and returns how many uses
// are refused.
func judge(ctx context.Context, dir string, patterns []string, ds map[string]decision, stdout, stderr io.Writer) (int, error) {
	c, version, err := census.OfDir(ctx, dir)
	if err != nil {
		return 0, err
	}
	open := undecided(c, ds)
	r, err := read(ctx, dir, systems(c.Ports), patterns)
	if err != nil {
		return 0, err
	}
	slices.SortFunc(r.uses, func(a, b use) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line), strings.Compare(a.id, b.id))
	})
	type row struct{ file, id, why string }
	counts, met := map[row]int{}, map[string]bool{}
	for _, u := range r.uses {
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
		counts[row{u.file, u.id, why}]++
		fmt.Fprintf(stderr, "%s:%d: %s: %s\n", u.file, u.line, u.id, why)
	}
	refused := 0
	rows := slices.SortedFunc(maps.Keys(counts), func(a, b row) int {
		return cmp.Or(strings.Compare(a.file, b.file), strings.Compare(a.id, b.id))
	})
	for _, k := range rows {
		refused += counts[k]
		if _, err := fmt.Fprintf(stdout, "%s\t%s\t%d\t%s\n", k.file, k.id, counts[k], k.why); err != nil {
			return 0, err
		}
	}
	for _, f := range r.unread {
		fmt.Fprintf(stderr, "not read, no system builds it: %s\n", f)
	}
	for _, name := range slices.Sorted(maps.Keys(open)) {
		if !met[name] {
			fmt.Fprintf(stderr, "undecided at %s, not used here: %s (%s)\n", version, name, open[name])
		}
	}
	fmt.Fprintf(stderr, "calls: %d uses refused in %d lines; %d identifiers differ by system, %d undecided\n",
		refused, len(rows), len(c.Differ), len(open))
	return refused, nil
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
