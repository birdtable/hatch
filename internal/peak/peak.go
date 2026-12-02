// Package peak runs a program and reports the memory peak of the set it starts against a limit.
//
// Built on: go-proc.
// Adds: nothing yet: the tests come first.
// Configured by: the caller, with --limit, --every, --for and --json.
package peak

import (
	"context"
	"io"

	"github.com/birdtable/go-proc/proc"
)

// config is a parsed command line.
type config struct {
	limit int64
}

// report is a run's memory read for printing.
type report struct{}

func summarize(proc.Result, map[int]string, config, string) report { return report{} }

func (report) text() string { return "" }

// Run is `hatch peak <args>`.
func Run(context.Context, []string, io.Writer, io.Writer) int { return 2 }
