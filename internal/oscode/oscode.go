// Package oscode is the frame of hatch oscode, which finds on Linux the code that would only go red on
// another system. Each half of it runs alone and has its own exit code; the falling list they share is
// in oscode/fall.
//
// Built on: the standard library.
// Adds: the choice of a half, and the exit codes they share.
// Configured by: the caller: the halves.
package oscode

import (
	"context"
	"fmt"
	"io"
)

// The exit codes of every half.
const (
	Green = 0
	Red   = 1
	Usage = 2
)

// A Half is one check of hatch oscode.
type Half struct {
	Name    string
	Summary string // one line of the usage
	Run     func(ctx context.Context, args []string, stdout, stderr io.Writer) int
}

func say(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, format, a...) //nolint:errcheck // a line for a reader: a failed write changes no exit code
}

func usage(w io.Writer, halves []Half) {
	say(w, "usage: hatch oscode <half> [args]\n\nFinds code that knows one operating system. Each half runs alone:\n")
	for _, h := range halves {
		say(w, "  %-6s %s\n", h.Name, h.Summary)
	}
	if len(halves) == 0 {
		say(w, "  (none in this release)\n")
	}
	say(w, "\nexit codes of hatch oscode:\n  0  green\n  1  red\n  2  a usage or run error\n")
}

// Run runs the half args names with the rest of them.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, halves ...Half) int {
	if len(args) > 0 {
		switch args[0] {
		case "-h", "-help", "--help":
			usage(stderr, halves)
			return Usage
		}
		for _, h := range halves {
			if h.Name == args[0] {
				return h.Run(ctx, args[1:], stdout, stderr)
			}
		}
		say(stderr, "hatch oscode: it has no half %q\n", args[0])
	}
	usage(stderr, halves)
	return Usage
}
