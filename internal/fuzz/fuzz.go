// Package fuzz is hatch fuzz: it finds every Fuzz target of a module's packages, as the go command
// lists them for this system, and runs each for a bounded time, a few at once, since go test -fuzz
// takes one target per package per run.
//
// Built on: the standard library, and go-proc's proc.Run, which starts the go command.
package fuzz

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/birdtable/go-proc/proc"
)

const (
	exitGreen = 0
	exitRed   = 1
	exitUsage = 2
	exitNoGo  = 3
)

const (
	// listTimeout is how long go test -list may take: it builds every test binary it lists.
	listTimeout = 30 * time.Minute
	// drain is how long a run's output is waited for once its tree is ended.
	drain = 10 * time.Second
	// maxOutput is how much of each stream of one go command is kept.
	maxOutput = 64 << 20
)

const usage = `usage: hatch fuzz [-C <dir>] [-fuzztime <time>] [-grace <duration>] [-jobs <n>] [<packages>...]

hatch fuzz lists the Fuzz targets of the packages (./... by default) with go test -list, as they
build on this system, and runs each alone, as go test -run '^$' -fuzz '^<target>$' -fuzztime <time>
-parallel <workers> <package>, in -C (default the working folder).

  -fuzztime  how long each target fuzzes, a duration or a count such as 100x (default 1m)
  -grace     how long past -fuzztime a target may run before it fails (default 30s); with a count,
             the target's whole run, its build included, is held to -grace
  -jobs      how many targets run at once (default a quarter of the CPUs, at least one); each run
             gets the CPUs divided by -jobs as its workers, and the whole of -fuzztime

No target starts after the first one fails. Each target's output is printed in one piece, with its
result after it; a failing input is named with the command that replays it. go writes a failing
input under the package's testdata/fuzz, and hatch writes, commits and deletes nothing there.

exit codes of hatch fuzz:
  0  every target ran green, or there is no target
  1  a target failed, did not stop in time, or a package's tests do not build
  2  a usage error
  3  go is not on PATH
`

// Target is one Fuzz function and the package that holds it, by import path.
type Target struct{ Name, Pkg string }

// lister is the targets of pkgs in dir, as the go command lists them.
type lister func(ctx context.Context, dir string, pkgs []string) ([]Target, error)

// runner is one go test -fuzz run of t, ending when ctx does; it returns what the run printed.
type runner func(ctx context.Context, dir string, t Target, fuzztime string, workers int) (string, error)

// limiter is the context one target runs under: it ends with context.DeadlineExceeded when the
// target has run its time. Run uses the wall clock; a test hands one that ends on a signal, so no
// verdict reads how fast a loaded host schedules anything.
type limiter func(context.Context, Target) (context.Context, context.CancelFunc)

// plan is what one run is told: where, what, for how long, and how wide.
type plan struct {
	dir      string
	pkgs     []string
	fuzztime string
	jobs     int
	cpus     int
}

// Run runs hatch fuzz and returns its exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	cpus := runtime.NumCPU()
	dir := fl.String("C", ".", "")
	fuzztime := fl.String("fuzztime", "1m", "")
	grace := fl.Duration("grace", 30*time.Second, "")
	jobs := fl.Int("jobs", defaultJobs(cpus), "")
	if err := fl.Parse(args); err != nil || *jobs < 1 || *grace <= 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	span, ok := fuzzSpan(*fuzztime)
	if !ok {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	goPath, err := exec.LookPath("go")
	if errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintln(stderr, "hatch fuzz: go not found on PATH")
		return exitNoGo
	}
	if err == nil {
		goPath, err = filepath.Abs(goPath)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hatch fuzz:", err)
		return exitUsage
	}
	pkgs := fl.Args()
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	limit := func(c context.Context, _ Target) (context.Context, context.CancelFunc) {
		return context.WithTimeout(c, span+*grace)
	}
	p := plan{dir: *dir, pkgs: pkgs, fuzztime: *fuzztime, jobs: *jobs, cpus: cpus}
	return command(ctx, p, goList(goPath), goFuzz(goPath, span+*grace), limit, stdout, stderr)
}

// defaultJobs is a quarter of the CPUs, at least one: each target starts its own workers, so more
// would make the targets fight over the same cores.
func defaultJobs(cpus int) int { return max(1, cpus/4) }

// fuzzSpan is the time -fuzztime asks for: a duration above zero, or a count (100x), which asks for
// none, so the limit is the grace alone.
func fuzzSpan(s string) (time.Duration, bool) {
	if n, ok := strings.CutSuffix(s, "x"); ok {
		c, err := strconv.Atoi(n)
		return 0, err == nil && c > 0
	}
	d, err := time.ParseDuration(s)
	return d, err == nil && d > 0
}

// command lists the targets and runs every one, at most p.jobs at once, and returns the exit code.
func command(ctx context.Context, p plan, list lister, run runner, limit limiter, stdout, stderr io.Writer) int {
	targets, err := list(ctx, p.dir, p.pkgs)
	if err != nil {
		fmt.Fprintf(stderr, "hatch fuzz: %v\n", err)
		return exitRed
	}
	if len(targets) == 0 {
		fmt.Fprintf(stdout, "fuzz: no fuzz target in %s\ncount: 0 tests\n", strings.Join(p.pkgs, " "))
		return exitGreen
	}
	workers := max(1, p.cpus/p.jobs)
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		first  string
		failed []string
		slots  = make(chan struct{}, p.jobs)
	)
	for _, t := range targets {
		slots <- struct{}{}
		mu.Lock()
		stop := first != "" || ctx.Err() != nil
		mu.Unlock()
		if stop {
			<-slots
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			tctx, cancel := limit(ctx, t)
			text, err := run(tctx, p.dir, t, p.fuzztime, workers)
			late := errors.Is(tctx.Err(), context.DeadlineExceeded)
			cancel()
			var result string
			switch {
			case late:
				err = errors.New("did not stop within its time and grace")
				result = fmt.Sprintf("fuzz: %s in %s FAILED: %v", t.Name, t.Pkg, err)
			case err != nil:
				result = fmt.Sprintf("fuzz: %s in %s FAILED: %v", t.Name, t.Pkg, err)
				if id := failingInput(text, t.Name); id != "" {
					result += "\n" + replay(t, id)
				}
			default:
				result = fmt.Sprintf("fuzz: %s in %s ok", t.Name, t.Pkg)
			}
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(stdout, "fuzz: %s in %s for %s\n%s%s\n", t.Name, t.Pkg, p.fuzztime, withNewline(text), result)
			if err != nil {
				if first == "" {
					first = t.Name + " in " + t.Pkg
				}
				failed = append(failed, t.Name)
			}
		})
	}
	wg.Wait()
	switch {
	case first != "":
		fmt.Fprintf(stdout, "fuzz: %d of %d targets failed (%s); the first was %s\n", len(failed), len(targets), strings.Join(failed, ", "), first)
		return exitRed
	case ctx.Err() != nil:
		fmt.Fprintf(stderr, "hatch fuzz: %v\n", ctx.Err())
		return exitRed
	}
	fmt.Fprintf(stdout, "fuzz: %d targets, %d at a time, %s each: all ok\ncount: %d tests\n", len(targets), p.jobs, p.fuzztime, len(targets))
	return exitGreen
}

func withNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// safeInput is an input name a shell takes as it is inside single quotes, and a regexp needs no
// escape for but its dots: go's own names are hex, and f.Add's are seed#<n>. A seed file's name is
// the repository's, and can hold anything a file name can.
var safeInput = regexp.MustCompile(`^[A-Za-z0-9._#+-]+$`)

// replay names the failing input of t, with the go command that replays it when the name is safe
// to paste into a shell; any other name is quoted, and no command is printed.
func replay(t Target, id string) string {
	if !safeInput.MatchString(id) {
		return fmt.Sprintf("fuzz: %s failing input %q; no replay line, as its name is not safe for a shell", t.Name, id)
	}
	return fmt.Sprintf("fuzz: %s failing input %s; replay: go test -run '^%s$/^%s$' %s", t.Name, id, t.Name, regexp.QuoteMeta(id), t.Pkg)
}

// failingInput is the name of the input a failed run of target names: the one go wrote under
// testdata/fuzz, the seed corpus entry that failed, or the corpus entry whose subtest failed.
func failingInput(text, target string) string {
	q := regexp.QuoteMeta(target)
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`Failing input written to testdata/fuzz/` + q + `/(\S+)`),
		regexp.MustCompile(`failure while testing seed corpus entry: ` + q + `/(\S+)`),
		regexp.MustCompile(`--- FAIL: ` + q + `/(\S+) `),
	} {
		if m := re.FindStringSubmatch(text); m != nil {
			return m[1]
		}
	}
	return ""
}

// fuzzName is a line of go test -list that names a fuzz target.
var fuzzName = regexp.MustCompile(`^Fuzz[\p{L}\p{N}_]*$`)

// goList lists the targets with go test -list '^Fuzz', which reads build tags as this system does.
// A target's lines come before its package's ok line; a package's tests that do not build fail it.
func goList(goPath string) lister {
	return func(ctx context.Context, dir string, pkgs []string) ([]Target, error) {
		res, err := proc.Run(ctx, proc.Cmd{
			Path:      goPath,
			Args:      append([]string{"test", "-list", "^Fuzz"}, pkgs...),
			Dir:       dir,
			Env:       os.Environ(),
			Timeout:   listTimeout,
			Drain:     drain,
			MaxOutput: maxOutput,
		})
		if err != nil {
			return nil, fmt.Errorf("go test -list did not run to its end: %w", err)
		}
		if res.Code != 0 {
			return nil, fmt.Errorf("go test -list exited %d:\n%s%s", res.Code, res.Stdout, res.Stderr)
		}
		return parseList(res.Stdout), nil
	}
}

// parseList reads go test -list's output: names, then the package's "ok" line.
func parseList(out []byte) []Target {
	var targets []Target
	var names []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if fuzzName.MatchString(line) {
			names = append(names, line)
			continue
		}
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "ok" {
			for _, n := range names {
				targets = append(targets, Target{Name: n, Pkg: f[1]})
			}
			names = nil
		}
	}
	return targets
}

// fuzzArgs is the go command line for one target: the target alone, its tests off, for the whole
// of fuzztime, with workers fuzz workers.
func fuzzArgs(t Target, fuzztime string, workers int) []string {
	return []string{"test", "-run", "^$", "-fuzz", "^" + regexp.QuoteMeta(t.Name) + "$",
		"-fuzztime", fuzztime, "-parallel", strconv.Itoa(workers), t.Pkg}
}

// goFuzz runs one target through go-proc, its output in one buffer in the order written. ctx
// holds the run to its time; proc's own timeout, a little later, is the backstop.
func goFuzz(goPath string, limit time.Duration) runner {
	return func(ctx context.Context, dir string, t Target, fuzztime string, workers int) (string, error) {
		var buf lockedBuffer
		res, err := proc.Run(ctx, proc.Cmd{
			Path:      goPath,
			Args:      fuzzArgs(t, fuzztime, workers),
			Dir:       dir,
			Env:       os.Environ(),
			Stdout:    &buf,
			Stderr:    &buf,
			Timeout:   limit + drain,
			Drain:     drain,
			MaxOutput: maxOutput,
		})
		if err != nil {
			return buf.String(), fmt.Errorf("did not run to its end: %w", err)
		}
		if res.Code != 0 {
			return buf.String(), fmt.Errorf("go test exited %d", res.Code)
		}
		return buf.String(), nil
	}
}

// lockedBuffer is one buffer both streams of a run write to.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
