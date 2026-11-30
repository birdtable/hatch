// Package format holds a module's Go files to gofmt.
//
// Built on: the standard library, and go-proc's proc.Run, which starts gofmt.
// Adds: the verdict of gofmt -l: each file it would change is a line on stdout, and any is red.
// Configured by: the caller, through --dir. hatch holds no list of files.
package format

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/ending"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
	exitNoFmt = 3
	fmtTime   = time.Minute
	fmtMax    = 64 << 20
)

const usage = `usage: hatch fmt [--dir <folder>]

hatch fmt runs gofmt -l over --dir (default .) and is red when it lists a file: each file gofmt would change is
a line on stdout. A file gofmt cannot parse is red too, with gofmt's words on stderr.

exit codes of hatch fmt:
  0  green: gofmt would change no file
  1  red: a file would change, or gofmt could not finish
  2  a usage error
  3  gofmt not found on PATH
`

// Run is hatch fmt: it runs gofmt -l in --dir, prints each file it lists and answers the exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("fmt", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", ".", "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 || *dir == "" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	path, err := exec.LookPath("gofmt")
	if errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintln(stderr, "hatch fmt: gofmt not found on PATH")
		return exitNoFmt
	}
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hatch fmt:", err)
		return exitUsage
	}
	res, err := proc.Run(ctx, ending.Graced(proc.Cmd{
		Path:      path,
		Args:      []string{"-l", "."},
		Dir:       *dir,
		Env:       os.Environ(),
		Timeout:   fmtTime,
		MaxOutput: fmtMax,
		Drain:     2 * time.Second,
	}))
	if err != nil {
		fmt.Fprintf(stderr, "hatch fmt: gofmt did not run to its end: %v\n", err)
		return exitRed
	}
	list := strings.TrimSpace(string(res.Stdout))
	if list != "" {
		fmt.Fprintln(stdout, list)
	}
	if res.Code != 0 {
		fmt.Fprintf(stderr, "hatch fmt: gofmt exited %d: %s\n", res.Code, strings.TrimSpace(string(res.Stderr)))
		return exitRed
	}
	if list != "" {
		fmt.Fprintf(stderr, "hatch fmt: %d files would change\n", strings.Count(list, "\n")+1)
		return exitRed
	}
	return exitGreen
}
