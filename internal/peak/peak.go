// Package peak runs a program and reports the memory peak of the set it starts against a limit.
//
// Built on: go-proc, whose Cmd.Memory samples the run's process set (the program, its descendants,
// and on macOS the helpers of an app that is its own responsible process) and whose Table names a
// process by its pid; and go-files' write, which makes the --json file whole.
// Adds: the command line, a line a sample and a summary (the peak total, when it came, the peak of
// each process name, and the limit read as within or over), the --json file of every sample, and the
// exit codes: 0 within, 1 over, 2 when the set could not be read.
// Configured by: the caller, with --limit, --every, --for and --json.
package peak

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/birdtable/go-files/write"
	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/ending"
)

const (
	// longest bounds a run with no --for: go-proc gives every run a deadline.
	longest = 24 * time.Hour
	// maxOutput is how much of each of the program's streams go-proc keeps.
	maxOutput = 256 << 20
)

const (
	exitWithin = 0
	exitOver   = 1
	exitUsage  = 2
)

const usage = `usage: hatch peak [--limit <size>] [--every <duration>] [--for <duration>] [--json <file>] -- <program> [args...]
       hatch peak --pid <pid> [--limit <size>] [--every <duration>] [--for <duration>] [--json <file>]

With --pid, samples a process that is already running, and its set, in place of one hatch starts;
nothing is signalled or ended, and the sampling ends when that process does, --for passes, or an
interrupt is caught. It is refused for a pid no process has and for one whose figure the system will
not give this user.

Runs the program and reports the memory peak of the set it starts, against a limit: the program and
every process it starts, and on macOS the helpers of an app that is its own responsible process
(WebKit's WebContent, Networking and GPU among them). The figure is a process's physical footprint
on macOS, its proportional set size on Linux and its private working set on Windows.

  --limit  the most the set may use, as 300MiB, 2GiB or a byte count; none is the default
  --every  the time between samples, at least 50ms; 1s is the default
  --for    end the run after this long: the program is ended and the summary is printed; 24h if not given
  --json   write every sample to <file>, replacing it whole

A line a sample is printed to stderr when the run ends, then a summary: the peak total, when it
came, the peak of each process name, and the limit as "within" or "over". The program's own output
goes to stdout and stderr as it comes. A run ends when the program exits, --for passes, or an
interrupt is caught.

Exit codes:
  0  within the limit, or no limit given
  1  over the limit
  2  a usage error, or the set could not be read
`

// Run is `hatch peak <args>`.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, stdout, stderr, disclaimHere())
}

// disclaimHere is whether go-proc holds a Disclaim run here: macOS's alone, which go-proc says, so no
// system's name is read in this package.
func disclaimHere() bool {
	_, err := proc.Holds(proc.Cmd{Path: os.Args[0], Timeout: time.Second, MaxOutput: 1, Disclaim: true})
	return err == nil
}

// config is a parsed command line.
type config struct {
	pid      int
	limit    int64
	every    time.Duration
	runFor   time.Duration
	jsonFile string
	program  string
	args     []string
}

func parse(args []string) (config, error) {
	c := config{every: time.Second}
	i := slices.Index(args, "--")
	flags, program := args, []string(nil)
	if i >= 0 {
		flags, program = args[:i], args[i+1:]
	}
	fl := flag.NewFlagSet("hatch peak", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	fl.IntVar(&c.pid, "pid", 0, "")
	limit := fl.String("limit", "", "")
	fl.DurationVar(&c.every, "every", time.Second, "")
	fl.DurationVar(&c.runFor, "for", 0, "")
	fl.StringVar(&c.jsonFile, "json", "", "")
	if err := fl.Parse(flags); err != nil {
		return c, err
	}
	pidSet := false
	fl.Visit(func(f *flag.Flag) { pidSet = pidSet || f.Name == "pid" })
	switch {
	case pidSet && i >= 0:
		return c, errors.New("give --pid or a program after --, not both")
	case pidSet && c.pid < 1:
		return c, errors.New("--pid must be above zero")
	case !pidSet && i < 0:
		return c, errors.New("no -- before the program")
	case !pidSet && len(program) == 0:
		return c, errors.New("no program after --")
	}
	if fl.NArg() > 0 {
		return c, fmt.Errorf("unexpected argument %q before --", fl.Arg(0))
	}
	if *limit != "" {
		n, err := parseSize(*limit)
		if err != nil {
			return c, fmt.Errorf("--limit: %w", err)
		}
		c.limit = n
	}
	if c.every < proc.SampleFloor {
		return c, fmt.Errorf("--every %v is under the floor of %v: each sample lists every process of the system; give %v or more", c.every, proc.SampleFloor, proc.SampleFloor)
	}
	if c.runFor < 0 {
		return c, errors.New("--for is negative")
	}
	if len(program) > 0 {
		c.program, c.args = program[0], program[1:]
	}
	return c, nil
}

// units are the suffixes parseSize takes, the longest first: binary ones count 1024s, the others 1000s.
var units = []struct {
	suffix string
	size   int64
}{
	{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
	{"KB", 1000}, {"MB", 1000 * 1000}, {"GB", 1000 * 1000 * 1000}, {"TB", 1000 * 1000 * 1000 * 1000},
	{"B", 1},
}

// parseSize reads 300MiB, 2GB or a bare byte count as bytes. A size of zero or less is refused, so
// --limit 0 is never read as none.
func parseSize(s string) (int64, error) {
	num, mult := s, int64(1)
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			num, mult = strings.TrimSpace(strings.TrimSuffix(s, u.suffix)), u.size
			break
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a size above zero: give a whole number and a unit, as 300MiB", s)
	}
	if n > (1<<63-1)/mult {
		return 0, fmt.Errorf("%q is too large", s)
	}
	return n * mult, nil
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, disclaim bool) int {
	c, err := parse(args)
	if err != nil {
		fmt.Fprintf(stderr, "hatch peak: %v\n\n%s", err, usage)
		return exitUsage
	}
	var res proc.Result
	var ended string
	var named map[int]string
	if c.pid > 0 {
		names := watch(ctx, min(c.every, 250*time.Millisecond))
		var err error
		res.Memory, ended, err = attached(ctx, c)
		named = names.stop()
		if err != nil {
			fmt.Fprintf(stderr, "hatch peak: %v\n", err)
			return exitUsage
		}
	} else {
		path, err := exec.LookPath(c.program)
		if err == nil {
			path, err = filepath.Abs(path)
		}
		if err != nil {
			fmt.Fprintf(stderr, "hatch peak: %s not found on PATH\n", c.program)
			return exitUsage
		}
		timeout := c.runFor
		if timeout == 0 {
			timeout = longest
		}
		names := watch(ctx, min(c.every, 250*time.Millisecond))
		res, err = proc.Run(ctx, ending.Graced(proc.Cmd{
			Path:    path,
			Args:    c.args,
			Env:     os.Environ(),
			Timeout: timeout,
			// go-proc keeps each stream up to this and ends a program that writes more, as an error.
			MaxOutput: maxOutput,
			Stdout:    stdout,
			Stderr:    stderr,
			Disclaim:  disclaim,
			Memory:    proc.Sampling{Every: c.every, Limit: c.limit},
		}))
		named = names.stop()
		var normal bool
		ended, normal = endOf(err)
		if !normal {
			fmt.Fprintf(stderr, "hatch peak: %v\n", err)
			return exitUsage
		}
	}
	rep := summarize(res, named, c, ended)
	fmt.Fprint(stderr, rep.text())
	if c.jsonFile != "" {
		data, err := rep.json(c)
		if err == nil {
			err = write.File(c.jsonFile, data)
		}
		if err != nil {
			fmt.Fprintf(stderr, "hatch peak: --json: %v\n", err)
			return exitUsage
		}
	}
	switch {
	case rep.unread:
		return exitUsage
	case res.Memory.Over:
		return exitOver
	}
	return exitWithin
}

// attached samples the process c.pid and its set, which go-proc's Attach reads, until the process
// ends, --for passes or ctx ends. It gives what Stop read and how the sampling ended: "for",
// "interrupt", or "" for the process's own end.
func attached(ctx context.Context, c config) (proc.Memory, string, error) {
	s, err := proc.Attach(c.pid, proc.Sampling{Every: c.every, Limit: c.limit})
	switch {
	case errors.Is(err, proc.ErrNoProcess):
		return proc.Memory{}, "", fmt.Errorf("no process %d", c.pid)
	case err != nil:
		return proc.Memory{}, "", err
	}
	var forC <-chan time.Time
	if c.runFor > 0 {
		t := time.NewTimer(c.runFor)
		defer t.Stop()
		forC = t.C
	}
	var ended string
	select {
	case <-s.Done():
	case <-forC:
		ended = "for"
	case <-ctx.Done():
		ended = "interrupt"
	}
	return s.Stop(), ended, nil
}

// endOf says how a run that go-proc ended itself ended: "for" at --for, "interrupt" at the caller's
// context, and "" with false for any other error, which is no normal end. A run with no error ended
// by the program's own exit: "" with true.
func endOf(err error) (string, bool) {
	if err == nil {
		return "", true
	}
	all := []error{err}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		all = j.Unwrap()
	}
	var end string
	for _, e := range all {
		w, ok := errors.AsType[proc.Ended](e)
		switch {
		case ok && w.Why == proc.WhyDeadline:
			end = "for"
		case ok && w.Why == proc.WhyCancelled:
			end = "interrupt"
		case errors.Is(e, context.Canceled), errors.Is(e, context.DeadlineExceeded):
		default:
			return "", false
		}
	}
	return end, end != ""
}

// namer records the name of every process it sees in the process table while a run goes: a sample
// holds pids only, and a helper that has ended is not in the table afterwards.
type namer struct {
	mu    sync.Mutex
	seen  map[int]proc.Proc
	done  chan struct{}
	ended chan struct{}
}

// watch reads the process table now and at each tick until stop or ctx ends.
func watch(ctx context.Context, every time.Duration) *namer {
	n := &namer{seen: map[int]proc.Proc{}, done: make(chan struct{}), ended: make(chan struct{})}
	go func() {
		defer close(n.ended)
		t := time.NewTicker(max(every, proc.SampleFloor))
		defer t.Stop()
		for {
			n.read()
			select {
			case <-t.C:
			case <-n.done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return n
}

func (n *namer) read() {
	tab, err := proc.Table()
	if err != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for pid, p := range tab {
		if old, ok := n.seen[pid]; !ok || old.Born != p.Born {
			n.seen[pid] = p
		}
	}
}

// stop reads the table one last time and gives each name by pid.
func (n *namer) stop() map[int]string {
	close(n.done)
	<-n.ended
	n.read()
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make(map[int]string, len(n.seen))
	for pid, p := range n.seen {
		out[pid] = p.Name
	}
	return out
}

// report is a run's memory read for printing: the same figures to stderr and to --json.
type report struct {
	res    proc.Result
	names  map[int]string
	limit  int64
	ended  string
	pid    int // the process attached to, or 0 for a program the run started
	peakAt int // the index of the peak's sample
	byName []namePeak
	unread bool // no sample holds a figure for any process: the set could not be read
}

type namePeak struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

func summarize(res proc.Result, names map[int]string, c config, ended string) report {
	r := report{res: res, names: names, limit: c.limit, ended: ended, pid: c.pid}
	best := map[string]int64{}
	read := false
	for i, s := range res.Memory.Samples {
		if len(s.Bytes) > 0 {
			read = true
		}
		if s.Total > res.Memory.Samples[r.peakAt].Total {
			r.peakAt = i
		}
		per := map[string]int64{}
		for pid, b := range s.Bytes {
			per[r.label(pid)] += b
		}
		for name, b := range per {
			best[name] = max(best[name], b)
		}
	}
	r.unread = !read
	for name, b := range best {
		r.byName = append(r.byName, namePeak{name, b})
	}
	slices.SortFunc(r.byName, func(a, b namePeak) int {
		switch {
		case a.Bytes > b.Bytes:
			return -1
		case a.Bytes < b.Bytes:
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return r
}

// label is the name of a pid, or the pid itself where no read of the table caught it.
func (r report) label(pid int) string {
	if n := r.names[pid]; n != "" {
		return n
	}
	return "pid " + strconv.Itoa(pid)
}

func mib(b int64) string { return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20)) }

// text is the lines a run prints to stderr when it ends: a line a sample, then the summary.
func (r report) text() string {
	var b strings.Builder
	m := r.res.Memory
	for i, s := range m.Samples {
		fmt.Fprintf(&b, "hatch peak: sample %d at %s: %s in %d processes", i+1, s.At.UTC().Format(time.RFC3339Nano), mib(s.Total), len(s.Bytes))
		if len(s.Unread) > 0 {
			fmt.Fprintf(&b, ", %d not read", len(s.Unread))
		}
		b.WriteString("\n")
	}
	if r.unread {
		b.WriteString("hatch peak: the set could not be read: no sample holds a figure for any process")
		if len(m.Samples) == 0 {
			b.WriteString(" (the program ended before the first sample: give a smaller --every)")
		}
		b.WriteString("\n")
		return b.String()
	}
	p := m.Samples[r.peakAt]
	fmt.Fprintf(&b, "hatch peak: peak %s at %s (sample %d of %d)\n", mib(m.Peak), p.At.UTC().Format(time.RFC3339Nano), r.peakAt+1, len(m.Samples))
	b.WriteString("hatch peak: the peak of each process name:\n")
	for _, n := range r.byName {
		fmt.Fprintf(&b, "hatch peak:   %s %s\n", n.Name, mib(n.Bytes))
	}
	switch {
	case r.limit == 0:
		b.WriteString("hatch peak: limit none\n")
	case m.Over:
		fmt.Fprintf(&b, "hatch peak: limit %s: over\n", mib(r.limit))
	default:
		fmt.Fprintf(&b, "hatch peak: limit %s: within\n", mib(r.limit))
	}
	what := "the program was"
	if r.pid > 0 {
		what = "the sampling was"
	}
	switch {
	case r.ended == "for":
		fmt.Fprintf(&b, "hatch peak: %s ended at --for\n", what)
	case r.ended == "interrupt":
		fmt.Fprintf(&b, "hatch peak: %s ended by an interrupt\n", what)
	case r.pid > 0:
		fmt.Fprintf(&b, "hatch peak: process %d ended\n", r.pid)
	default:
		fmt.Fprintf(&b, "hatch peak: the program exited %d\n", r.res.Code)
	}
	switch {
	case m.Responsible == -1:
		b.WriteString("hatch peak: helpers are not counted: macOS gave no responsible process at any sample, so the peak is the program and its descendants alone\n")
	case m.Responsible != 0:
		fmt.Fprintf(&b, "hatch peak: helpers are not counted: the program's responsible process is %d, not itself, so the peak is the program and its descendants alone\n", m.Responsible)
	}
	return b.String()
}

type jsonProc struct {
	PID   int    `json:"pid"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

type jsonSample struct {
	At        time.Time  `json:"at"`
	Total     int64      `json:"total"`
	Processes []jsonProc `json:"processes"`
	Unread    []int      `json:"unread"`
}

type jsonReport struct {
	Limit       int64        `json:"limit"`
	Peak        int64        `json:"peak"`
	Over        bool         `json:"over"`
	Responsible int          `json:"responsible"`
	Code        int          `json:"code"`
	Ended       string       `json:"ended"`
	ByName      []namePeak   `json:"by_name"`
	Samples     []jsonSample `json:"samples"`
}

// json is every sample and the summary, as one JSON document.
func (r report) json(c config) ([]byte, error) {
	m := r.res.Memory
	j := jsonReport{Limit: c.limit, Peak: m.Peak, Over: m.Over, Responsible: m.Responsible, Code: r.res.Code, Ended: r.ended, ByName: r.byName, Samples: []jsonSample{}}
	if j.ByName == nil {
		j.ByName = []namePeak{}
	}
	for _, s := range m.Samples {
		js := jsonSample{At: s.At.UTC(), Total: s.Total, Processes: []jsonProc{}, Unread: s.Unread}
		if js.Unread == nil {
			js.Unread = []int{}
		}
		pids := make([]int, 0, len(s.Bytes))
		for pid := range s.Bytes {
			pids = append(pids, pid)
		}
		slices.Sort(pids)
		for _, pid := range pids {
			js.Processes = append(js.Processes, jsonProc{pid, r.label(pid), s.Bytes[pid]})
		}
		j.Samples = append(j.Samples, js)
	}
	return json.MarshalIndent(j, "", "  ")
}
