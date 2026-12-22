// Package start runs a built program a number of times and holds its best start to a limit.
//
// Built on: go-proc, whose Run gives each run a tree of its own, ended whole at the run's exit or
// its deadline.
// Adds: the command line, a line a run, the best of the runs against the limit, and the exit codes:
// 0 within, 1 red (the best is over, or a run did not exit 0 in its time), 2 when nothing was judged.
// Configured by: the caller, with --runs, --best-max, --timeout and the program.
package start

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/birdtable/go-proc/proc"
)

const (
	exitWithin = 0
	exitRed    = 1
	exitUsage  = 2
)

const (
	// timeoutDefault bounds a run with no --timeout.
	timeoutDefault = time.Minute
	// maxOutput is how much of each of the program's streams go-proc keeps; a run that writes more is ended.
	maxOutput = 16 << 20
	// shownStderr is how much of a failed run's stderr is printed: its end, where the reason is.
	shownStderr = 4 << 10
)

const usage = `usage: hatch start --runs <n> --best-max <duration> [--timeout <duration>] -- <program> [args...]

Runs the program n times, one after another, and holds the best of the runs to a limit. A run is
timed from before the program is started until it has exited and what it left running is killed. The
page cache is not dropped between runs, so no run is a cold start.

  --runs      how many times the program is run, 1 or more
  --best-max  the most the best run may take, as 50ms or 2s
  --timeout   the most one run may take: past it the program and every process it started are
              killed, and the run is red; 1m if not given

Each run is printed as it ends, then the best. A run that does not exit 0 in its time is red and is
never the best; the end of its stderr is printed. The program's own output is not shown otherwise.

Exit codes:
  0  every run exited 0 and the best is within --best-max
  1  the best is over --best-max, or a run did not exit 0 in its time
  2  a usage error, a program that did not start, or an interrupt: nothing is judged
`

// config is a parsed command line.
type config struct {
	runs    int
	bestMax time.Duration
	timeout time.Duration
	program string
	args    []string
}

func parse(args []string) (config, error) {
	var c config
	i := slices.Index(args, "--")
	if i < 0 {
		return c, errors.New("no -- before the program")
	}
	fl := flag.NewFlagSet("hatch start", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.IntVar(&c.runs, "runs", 0, "")
	fl.DurationVar(&c.bestMax, "best-max", 0, "")
	fl.DurationVar(&c.timeout, "timeout", timeoutDefault, "")
	if err := fl.Parse(args[:i]); err != nil {
		return c, err
	}
	switch {
	case fl.NArg() > 0:
		return c, fmt.Errorf("unexpected argument %q before --", fl.Arg(0))
	case c.runs < 1:
		return c, errors.New("--runs must be 1 or more")
	case c.bestMax <= 0:
		return c, errors.New("--best-max must be above zero")
	case c.timeout <= 0:
		return c, errors.New("--timeout must be above zero")
	case i+1 == len(args):
		return c, errors.New("no program after --")
	}
	c.program, c.args = args[i+1], args[i+2:]
	return c, nil
}

// Run is `hatch start <args>`.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	c, err := parse(args)
	if err != nil {
		fmt.Fprintf(stderr, "hatch start: %v\n\n%s", err, usage)
		return exitUsage
	}
	path, err := exec.LookPath(c.program)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	switch {
	case errors.Is(err, exec.ErrNotFound):
		fmt.Fprintf(stderr, "hatch start: %s not found on PATH\n", c.program)
		return exitUsage
	case err != nil:
		// A path that is there and cannot be run says why.
		fmt.Fprintf(stderr, "hatch start: %v\n", err)
		return exitUsage
	}
	var best time.Duration
	good, red := 0, 0
	for n := 1; n <= c.runs; n++ {
		began := time.Now()
		// No Grace: past its deadline a run's tree is killed while its parents still name their
		// children, so a process the program put in a group of its own is reached too.
		res, err := proc.Run(ctx, proc.Cmd{Path: path, Args: c.args, Env: os.Environ(), Timeout: c.timeout, MaxOutput: maxOutput})
		took := time.Since(began)
		if ctx.Err() != nil {
			fmt.Fprintf(stderr, "hatch start: interrupted in run %d of %d: nothing is judged\n", n, c.runs)
			return exitUsage
		}
		var ended proc.Ended
		var why string
		switch {
		case errors.As(err, &ended) && ended.Why == proc.WhyDeadline:
			why = fmt.Sprintf("ended at the --timeout of %v", c.timeout)
		case errors.As(err, &ended):
			why = err.Error()
		case err != nil:
			fmt.Fprintf(stderr, "hatch start: run %d of %d: %v\n", n, c.runs, err)
			return exitUsage
		case res.Code != 0:
			why = fmt.Sprintf("exited %d after %v", res.Code, rounded(took))
		}
		if why != "" {
			red++
			fmt.Fprintf(stdout, "hatch start: run %d of %d: %s: red\n", n, c.runs, why)
			if tail := res.Stderr[max(0, len(res.Stderr)-shownStderr):]; len(tail) > 0 {
				fmt.Fprintf(stderr, "hatch start: run %d's stderr ends:\n%s\n", n, tail)
			}
			continue
		}
		fmt.Fprintf(stdout, "hatch start: run %d of %d: %v\n", n, c.runs, rounded(took))
		if good == 0 || took < best {
			best = took
		}
		good++
	}
	if good == 0 {
		fmt.Fprintf(stdout, "hatch start: no best: none of %d runs exited 0 in its time\n", c.runs)
		return exitRed
	}
	verdict, code := "within", exitWithin
	if best > c.bestMax {
		verdict, code = "over", exitRed
	}
	fmt.Fprintf(stdout, "hatch start: best %v of %d runs, limit %v: %s\n", rounded(best), c.runs, c.bestMax, verdict)
	if red > 0 {
		fmt.Fprintf(stdout, "hatch start: %d of %d runs red\n", red, c.runs)
		return exitRed
	}
	return code
}

// rounded is d to a tenth of a millisecond, for printing; the limit is read against d itself.
func rounded(d time.Duration) time.Duration { return d.Round(100 * time.Microsecond) }
