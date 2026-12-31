package oscalls

import (
	"context"
	"errors"
	"io"

	"github.com/birdtable/hatch/internal/census"
	"github.com/birdtable/hatch/internal/oscode/fall"
)

// Summary is the line of hatch oscode's usage for this half.
const Summary = "standard library calls that behave differently by system"

// A Request is what hatch oscode calls is asked for.
type Request struct {
	Dir      string   // the folder of the module
	Environ  []string // the environment the go tool runs in
	Patterns []string // the packages to read; none is ./...
	List     string   // the falling list, from the repository's root; "" spares nothing
	Base     string   // the list is held to its text at the merge base of this and HEAD
	Write    string   // when set, the list is rewritten first, with this reason for a first list
	Project  string   // the project's own bans and build tags, from the repository's root

	earlier earlierCensus // census.OfToolchain, when nil
}

// Check reads the module q names and holds it to the decisions: red is whether anything stands
// against it. A line of stdout is a use that nothing spares: file, identifier, count and why, split
// by tabs.
func Check(ctx context.Context, q Request, stdout, stderr io.Writer) (red bool, err error) {
	if q.Write != "" && q.List == "" {
		return false, errors.New("-write needs -list")
	}
	if q.earlier == nil {
		q.earlier = census.OfToolchain
	}
	patterns := q.Patterns
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	ds, err := parse(calls)
	if err != nil {
		return false, err
	}
	var own project
	hatch := ds
	if q.Project != "" {
		if own, err = readProject(ctx, q.Dir, q.Project); err != nil {
			return false, err
		}
		ds = own.over(ds)
	}
	f, err := find(ctx, module{dir: q.Dir, environ: q.Environ, patterns: patterns, tags: own.tags}, ds, stderr)
	if err != nil {
		return false, err
	}
	f.redAlready = redAlready(f.census, hatch)
	for _, name := range f.unmet(own.bans) {
		say(stderr, "calls: %s bans %s, which no use here is and which does not differ by system: check its spelling", q.Project, name)
	}
	var held fall.Result
	if q.List != "" {
		if held, err = hold(ctx, q, f, ds, own, stderr); err != nil {
			return false, err
		}
	}
	for k := range f.counts {
		if held.Spared[fall.Key{File: k.file, ID: k.id}] {
			delete(f.counts, k)
		}
	}
	refused, err := list(f.counts, stdout)
	if err != nil {
		return false, err
	}
	for _, n := range held.Notes {
		say(stderr, "calls: %s", n)
	}
	for _, p := range held.Problems {
		say(stderr, "calls: %s", p)
	}
	f.sum(refused, stderr)
	return refused > 0 || len(held.Problems) > 0, nil
}
