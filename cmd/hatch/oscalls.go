package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/birdtable/hatch/internal/oscalls"
	"github.com/birdtable/hatch/internal/oscode"
)

// oscodeCalls is hatch oscode calls under environ: its flags and then the package patterns.
func oscodeCalls(environ []string) oscode.Half {
	run := func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
		q := oscalls.Request{Environ: environ}
		set := flag.NewFlagSet("hatch oscode calls", flag.ContinueOnError)
		set.SetOutput(stderr)
		set.StringVar(&q.Dir, "C", ".", "the `folder` of the module")
		set.StringVar(&q.List, "list", "", "the falling list, a `file` named from the repository's root")
		set.StringVar(&q.Base, "base", "origin/main", "the list is held to its text at the merge base of this `commit` and HEAD")
		set.StringVar(&q.Write, "write", "", "rewrite the list first, with this `reason` for each line of a first list")
		set.StringVar(&q.Project, "project", "", "the project's own bans and build tags, a `file` named from the repository's root")
		if err := set.Parse(args); err != nil {
			return oscode.Usage
		}
		q.Patterns = set.Args()
		red, err := oscalls.Check(ctx, q, stdout, stderr)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "calls: %v\n", err) //nolint:errcheck // the exit code says it too
			return oscode.Usage
		case red:
			return oscode.Red
		}
		return oscode.Green
	}
	return oscode.Half{Name: "calls", Summary: oscalls.Summary, Run: run}
}
