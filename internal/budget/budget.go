// Package budget judges the wall time a tier took against its limit, and
// forgives an overrun only when the machine was loaded.
//
// Built on: the standard library, github.com/birdtable/go-proc/load (the
// load average, the CPU count it was read on and, on Windows, the CPUs that were busy) and go-proc/proc (the command --cpu runs, and the CPU
// time of its tree).
// Adds: --cpu, which judges a tier by the CPU time of its tree, user plus system, against a row of the
// caller's file, and names a tree it could not read whole; the load-aware verdict, which reads a limit from the caller's budgets
// file and judges strictly when the load is unknown; where the system keeps no load average (Windows), a
// verdict by the share of the CPUs that were busy, which the caller names; the CPU
// count on the load line, as a fact, and --loaded-when before-and-end.
// Configured by: the caller, in every flag of hatch budget; the package holds
// no project policy.
//
// Where the caller samples matters: --load-before is a sample from before the caller's first unit of work
// on the machine, and a sample taken between two tiers of one run holds the earlier tier's load. The end
// sample always holds the judged tier's own load, so --loaded-when end and either excuse a tier by its own
// work and are for a tier that does not load the machine; before and before-and-end, with a sample from
// before the run, tell another job's load from the tier's own.
package budget

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-proc/load"
)

const (
	exitDone   = 0
	exitFailed = 1
	exitUsage  = 2
)

const usage = `usage: hatch budget --budgets <file> --row <regexp> --tier <name> --since <unix seconds> [--prefix <text>] [--window <minutes> [--limit <load> --loaded-when <which>] [--load-before <load>] [--busy-share <share> [--busy-before <busy/CPUs>]]] [--noun <words>] [--excused <words>] [--advice <text>]
       hatch budget --cpu --cpu-row <regexp> --budgets <file> --row <regexp> --tier <name> --since <unix seconds> [the flags above] -- <command> [args]
       hatch budget --load --window <minutes>
       hatch budget --busy

hatch holds no policy: the caller names each value.
  --budgets      the budgets file (required); the id of a row is --prefix then --tier
  --row          a regular expression for one row of the file, with the named groups id and limit,
                 the limit in seconds, whole or decimal (required); each row is a match, a line of its own or several
  --tier         the budget to judge (required)
  --since        the second the tier started, in Unix seconds (required)
  --prefix       put before --tier to make the row id; unset, the id is --tier as given
  --window       the load average to read, 1, 5 or 15 minutes; unset, no load is read and an overrun
                 always fails
  --limit        the load above which an overrun is forgiven (needs --window and --loaded-when); unset,
                 the load excuses nothing
  --loaded-when  which sample must be above --limit (required with --limit):
                   before          the sample before the tier
                   end             the sample at its end
                   either          one of them: the end sample counts alone when none was taken before
                   before-and-end  both, so a tier with no sample before it is never excused
                 The end sample always holds the judged tier's own load. end and either therefore excuse a
                 tier by its own work, and are for a caller whose tier does not load the machine (it waits
                 on the network or on another host). To tell another job's load from the tier's own, pass
                 before or before-and-end with a sample from before the caller's run.
  --load-before  a load the caller sampled before its first unit of work on the machine (needs --window);
                 unset, none was sampled. A sample taken between two tiers of one run holds the earlier
                 tier's load and tells nothing about another job.
  --busy-share   above 0 and below 1: where the system keeps no load average (Windows), an overrun is forgiven
                 when more than this share of the CPUs was busy at the sample --loaded-when names (needs
                 --limit, whose figure is never compared with busy CPUs); unset, the busy CPUs excuse
                 nothing and are not read. A sample is half a second: it can catch a short peak, or miss
                 a job that stopped just before, and before-and-end asks for both samples. The sample at the
                 end is read only when the tier is over its limit, after the tier's own work has ended.
                 Where there is a load average, --busy-share and --busy-before change nothing.
  --busy-before  what --busy printed before the caller's first unit of work on the machine (needs --window);
                 unset, none was sampled
  --busy         print the CPUs busy over half a second, as busy/CPUs, and stop (Windows alone)
  --noun         what the load lines call the judged span (required with --limit); unset, the lines name none
  --excused      the words after "is over budget," on a forgiven overrun (required with --limit)
  --advice       the text that follows "is over its budget:" on a failure; unset, none is added
  --load         print the load average of --window and stop
  --cpu          judge the tier by the CPU time, user plus system, of the command after "--", which hatch
                 runs in a tree of its own, and not by wall time: CPU time is the same on a quiet machine
                 and a loaded one. The CPU row alone decides over or under: a tier over its wall limit with
                 its CPU under passes, and the output names the wall time and the load. The wall limit is
                 a hang guard only: a command still running at 10 times it is killed, and fails as hung.
                 The 1-minute load and the CPU count are read once, just before the command starts, and
                 printed on the CPU line.
                 The command gets the path of a control file in HATCH_BUDGET_CLOCK. A line "wait <who>"
                 appended to it pauses the hang guard's clock, "go" resumes it, and the wait is reported
                 ("budget: <id> waited <time> for <who>"). A command that writes "wait" and never "go" has
                 no hang guard from then on, and the report says so; one that writes nothing is judged as before.
                 With the load above the CPU count, a CPU time over budget is void ("time void: load L on N
                 CPUs") and the tier's result is its command's; at or under it, or with no load
                 figure or no CPU count, an overrun fails. A tier with no CPU row is refused by name, and never
                 judged by wall time alone. A tree that cannot be read whole is a failure that says why
                 ("tree not read: ..."): a descendant that outlived the command on Unix, no job object on
                 Windows. It is never a pass.
  --cpu-row      a regular expression for one row of the CPU limits in the file, with the named groups
                 id and limit, the limit in seconds (required with --cpu); the id is --prefix then --tier
`

// Limit is the limit of the budget id in the file's text, in seconds, from the rows the
// expression row matches: each match names its id and its limit in the groups id and limit. A limit
// is a whole or a decimal number; one that does not read as a number, or reads as NaN, an infinity
// or a negative number, gives no limit. An id with two rows has no limit: the first would win, and a
// second row added to raise a tier's ceiling would not be read. A file with CRLF line ends reads
// the same as one with LF.
func Limit(data []byte, row *regexp.Regexp, id string) (float64, bool) {
	return rowLimit(data, row, id, func(s string) (float64, bool) {
		n, err := strconv.ParseFloat(s, 64)
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0
	})
}

// cpuLimit is the CPU limit of the budget id, as Limit reads a wall limit but a whole number only.
func cpuLimit(data []byte, row *regexp.Regexp, id string) (int, bool) {
	return rowLimit(data, row, id, func(s string) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil
	})
}

// rowLimit is the one limit the rows give the id, read by parse; a limit parse refuses gives none.
func rowLimit[N int | float64](data []byte, row *regexp.Regexp, id string, parse func(string) (N, bool)) (N, bool) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	var limit N
	found := 0
	iid, ilim := row.SubexpIndex("id"), row.SubexpIndex("limit")
	for _, m := range row.FindAllSubmatch(data, -1) {
		if string(m[iid]) == id {
			n, ok := parse(string(m[ilim]))
			if !ok {
				return 0, false
			}
			limit, found = n, found+1
		}
	}
	return limit, found == 1
}

// LoadSource gives the load average of the machine now over window minutes (1, 5 or 15) and the
// number of CPUs it was read on, 0 when the source does not say.
type LoadSource func(ctx context.Context, window int) (load float64, cpus int, err error)

// Loaded says whether a tier counts as loaded, and by which sample. A sample
// that was not taken (before < 0) or could not be read (endErr) never counts:
// an unknown load excuses nothing. when is before, end, either or before-and-end:
// either counts the end sample alone when none was taken before, and
// before-and-end needs both samples above the limit.
func Loaded(before float64, end float64, endErr error, limit float64, when, noun string) (loaded bool, which string) {
	b := when != "end" && before >= 0 && before > limit
	e := when != "before" && endErr == nil && end > limit
	if when == "before-and-end" && !(b && e) {
		return false, ""
	}
	switch {
	case b && e:
		return true, fmt.Sprintf("load %.0f before %s and %.0f at its end, above the limit of %g", before, noun, end, limit)
	case b:
		return true, fmt.Sprintf("load %.0f before %s, above the limit of %g", before, noun, limit)
	case e:
		return true, fmt.Sprintf("load %.0f at the end of %s, above the limit of %g", end, noun, limit)
	}
	return false, ""
}

// Run is the budget command. It judges the wall time a tier took, from the
// second it started (--since, in Unix seconds) to now, against the limit of
// the row --prefix then --tier in the file --budgets names, read by the
// expression --row. It prints its lines on stdout, and fails over budget unless
// the tier was loaded: the load of --window minutes is above --limit at the
// sample --loaded-when names. With no --window or no --limit the load excuses
// nothing. --load alone prints the load average of --window, which a caller samples before its first unit
// of work on the machine and hands back as --load-before: a sample taken between two tiers of one run
// holds the earlier tier's load. The end sample always holds the judged tier's own load, so end and either
// excuse a tier by its own work; before and before-and-end, with a sample from before the run, tell another
// job's load from it.
func Run(ctx context.Context, args []string, now time.Time, load LoadSource, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("budget", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	budgets := fl.String("budgets", "", "the budgets file")
	rowExpr := fl.String("row", "", "one row of the file, with the groups id and limit")
	tier := fl.String("tier", "", "the budget to judge")
	prefix := fl.String("prefix", "", "put before --tier to make the row id")
	since := fl.Int64("since", 0, "the second the tier started, in Unix seconds")
	window := fl.Int("window", 0, "the load average to read, in minutes: 1, 5 or 15")
	limit := fl.Float64("limit", -1, "the load above which an overrun is forgiven")
	when := fl.String("loaded-when", "", "which sample must be above --limit: before, end, either or before-and-end")
	before := fl.Float64("load-before", -1, "the load sampled just before the tier started")
	noun := fl.String("noun", "", "what the load lines call the judged span")
	excused := fl.String("excused", "", "the words after \"is over budget,\" on a forgiven overrun")
	advice := fl.String("advice", "", "the text after \"is over its budget:\"")
	sample := fl.Bool("load", false, "print the load average and stop")
	busy := fl.Bool("busy", false, "print the busy CPUs and stop")
	share := fl.Float64("busy-share", 0, "the share of the CPUs busy above which an overrun is forgiven")
	busyText := fl.String("busy-before", "", "the busy CPUs sampled before the tier, as --busy printed them")
	cpu := fl.Bool("cpu", false, "judge the CPU time of the command after --")
	cpuRowExpr := fl.String("cpu-row", "", "one row of the CPU limits, with the groups id and limit")
	if err := fl.Parse(args); err != nil || (!*cpu && fl.NArg() != 0) {
		io.WriteString(stderr, usage)
		return exitUsage
	}
	set := map[string]bool{}
	fl.Visit(func(f *flag.Flag) { set[f.Name] = true })
	badWindow := set["window"] && *window != 1 && *window != 5 && *window != 15
	if *busy {
		s, err := BusySample(ctx)
		if err != nil {
			line(stderr, "hatch budget: %v", err)
			return exitFailed
		}
		line(stdout, "%s", s)
		return exitDone
	}
	if *sample {
		if !set["window"] || badWindow {
			io.WriteString(stderr, usage)
			return exitUsage
		}
		l, _, err := load(ctx, *window)
		if err != nil {
			fmt.Fprintf(stderr, "hatch budget: %s\n", unreadable(err))
			return exitFailed
		}
		fmt.Fprintf(stdout, "%.2f\n", l)
		return exitDone
	}
	needsLoad := set["limit"] || set["load-before"] || set["loaded-when"] || set["busy-before"]
	var busyBefore *busyReading
	badBusy := set["busy-share"] && !(set["limit"] && *share > 0 && *share < 1)
	if set["busy-before"] {
		r, ok := parseBusy(*busyText)
		busyBefore, badBusy = &r, badBusy || !ok
	}
	if *budgets == "" || *rowExpr == "" || *tier == "" || *since <= 0 || badWindow || badBusy ||
		(needsLoad && !set["window"]) ||
		(set["limit"] && (!(*limit >= 0) || !(*when == "before" || *when == "end" || *when == "either" || *when == "before-and-end"))) ||
		(set["limit"] && (strings.TrimSpace(*noun) == "" || strings.TrimSpace(*excused) == "")) ||
		(set["loaded-when"] && !set["limit"]) ||
		(*cpu && (*cpuRowExpr == "" || fl.NArg() == 0)) || (!*cpu && set["cpu-row"]) {
		io.WriteString(stderr, usage)
		return exitUsage
	}
	row, err := regexp.Compile("(?m)" + *rowExpr)
	if err != nil || row.SubexpIndex("id") < 0 || row.SubexpIndex("limit") < 0 {
		fmt.Fprintf(stderr, "hatch budget: --row must be an expression with the named groups id and limit: %v\n", err)
		io.WriteString(stderr, usage)
		return exitUsage
	}
	data, err := os.ReadFile(*budgets)
	if err != nil {
		fmt.Fprintf(stderr, "hatch budget: %v\n", err)
		return exitFailed
	}
	id := *prefix + *tier
	limitSecs, ok := Limit(data, row, id)
	if !ok {
		fmt.Fprintf(stderr, "hatch budget: %s has no single limit for %s\n", *budgets, id)
		return exitFailed
	}
	var cpuSecs int
	if *cpu {
		crow, err := regexp.Compile("(?m)" + *cpuRowExpr)
		if err != nil || crow.SubexpIndex("id") < 0 || crow.SubexpIndex("limit") < 0 {
			fmt.Fprintf(stderr, "hatch budget: --cpu-row must be an expression with the named groups id and limit: %v\n", err)
			io.WriteString(stderr, usage)
			return exitUsage
		}
		if cpuSecs, ok = cpuLimit(data, crow, id); !ok {
			fmt.Fprintf(stderr, "hatch budget: --cpu: %s has no single CPU limit for %s, and a tier is never judged by wall time alone under --cpu\n", *budgets, id)
			return exitFailed
		}
	}
	cpuFailed := false
	var used time.Duration
	if *cpu {
		// The host's load is read once, just before the timed run starts: the 1-minute average and the
		// CPUs it was read on. Never at its end or during it, since the run's own threads raise the load.
		// It is printed on the CPU line, a CPU time over budget with that load above
		// the CPU count is void, and the same load stretches the hang guard.
		host := readHost(ctx, load)
		multiple := host.hangMultiple()
		began := time.Now()
		code, u, err := measure(ctx, id, fl.Args(), hangAfter(limitSecs, multiple), host.hangWords(multiple), stdout, stderr)
		now = now.Add(time.Since(began))
		// A command that failed is red for that, whatever else the run says: its exit is named first, and
		// a tree not read after it (on Windows a console host the job still holds, say).
		switch {
		case code != 0 && err != nil:
			fmt.Fprintf(stderr, "hatch budget: %s: the command exited %d; %v\n", id, code, err)
			return exitFailed
		case code != 0:
			fmt.Fprintf(stderr, "hatch budget: %s: the command exited %d\n", id, code)
			return exitFailed
		case err != nil:
			fmt.Fprintf(stderr, "hatch budget: %s: %v\n", id, err)
			return exitFailed
		}
		used = u
		fmt.Fprintf(stdout, "budget: %s used %.1f s of CPU of %d s%s\n", id, used.Seconds(), cpuSecs, host.words())
		if used.Seconds() > float64(cpuSecs) {
			if host.void() {
				fmt.Fprintf(stdout, "budget: %s used %.1f s of CPU, over %d s: %s; the result is its members'\n", id, used.Seconds(), cpuSecs, host.voidWords())
			} else {
				fmt.Fprintf(stderr, "hatch budget: %s is over its CPU budget\n", id)
				cpuFailed = true
			}
		}
	}
	took := float64(now.Unix() - *since) // whole seconds, as --since is
	if took < 0 {
		fmt.Fprintf(stderr, "hatch budget: %s: --since %d is %g s after now, so took is negative: the clock went backwards, and a negative took is never a pass\n", id, *since, -took)
		return exitFailed
	}
	fmt.Fprintf(stdout, "budget: %s took %g s of %g s\n", id, took, limitSecs)
	span := ""
	if *noun != "" {
		span = " " + *noun
	}
	var end float64
	var cpus int
	var endErr error
	noAverage := false
	if set["window"] {
		end, cpus, endErr = load(ctx, *window)
		switch {
		case endErr != nil:
			fmt.Fprintf(stdout, "budget: %s\n", unreadable(endErr))
		case *before >= 0:
			fmt.Fprintf(stdout, "budget: load %.1f before%s, %.1f at its end%s\n", *before, span, end, onCPUs(cpus))
		default:
			fmt.Fprintf(stdout, "budget: load %.1f at its end%s; none was sampled before%s\n", end, onCPUs(cpus), span)
		}
		noAverage = keepsNoAverage(endErr)
		if noAverage && busyBefore != nil {
			line(stdout, "budget: %s before%s", busyFigure(*busyBefore), span)
		}
	}
	if *cpu {
		if took > limitSecs {
			fmt.Fprintf(stdout, "budget: %s is over its wall limit of %g s, and passes or fails on its CPU time alone: --cpu judges CPU time, and wall time only kills a hung command\n", id, limitSecs)
		}
		return verdict(cpuFailed)
	}
	if took <= limitSecs {
		return exitDone
	}
	if set["limit"] {
		if loaded, which := Loaded(*before, end, endErr, *limit, *when, *noun); loaded {
			fmt.Fprintf(stdout, "budget: %s is over budget, %s: %s\n", id, *excused, which)
			return exitDone
		}
	}
	if noAverage && set["busy-share"] {
		if loaded, which := busyLoaded(ctx, busyBefore, *share, *when, *noun, stdout); loaded {
			line(stdout, "budget: %s is over budget, %s: %s", id, *excused, which)
			return exitDone
		}
	}
	msg := fmt.Sprintf("hatch budget: %s is over its budget", id)
	if *advice != "" {
		msg += ": " + *advice
	}
	fmt.Fprintln(stderr, msg)
	if errors.Is(endErr, ErrNoLoadAverage) {
		// No load average here, so the overrun is not known to be load-free either.
		fmt.Fprintf(stderr, "hatch budget: %s\n", unreadable(endErr))
	}
	return exitFailed
}

// hangFactor is how many times its wall limit a command under --cpu may run before it is killed as hung:
// a loaded machine slows a tier without hanging it, so the wall limit itself is no deadline.
const hangFactor = 10

// hangCap is the most the load may stretch hangFactor by, so a command that really hangs on a loaded
// machine still dies and frees what it holds.
const hangCap = 4

// hangAfter is when a command whose tier has the wall limit given is killed as hung, at the multiple
// given; a row replaces it.
var hangAfter = func(limit, multiple float64) time.Duration {
	return time.Duration(limit * multiple * float64(time.Second))
}

// verdict is the exit code of a tier whose wall time is judged: it fails when its CPU time was over.
func verdict(cpuFailed bool) int {
	if cpuFailed {
		return exitFailed
	}
	return exitDone
}

// voidWindow is the load average, in minutes, that voids a CPU time over budget.
const voidWindow = 1

// hostLoad is the host's load just before a --cpu run starts, read once.
type hostLoad struct {
	load float64
	cpus int
	err  error
}

func readHost(ctx context.Context, load LoadSource) hostLoad {
	l, n, err := load(ctx, voidWindow)
	return hostLoad{l, n, err}
}

// void says the load was above the CPU count, the machine's own figure read at run time and never a
// fixed one, so it holds on every machine: a CPU time measured then says more about the machine than about the tier. With no
// load figure, or no CPU count, it is never void, and the tier is judged as it always was.
func (h hostLoad) void() bool {
	return h.err == nil && h.cpus > 0 && h.load > float64(h.cpus)
}

// hangMultiple is how many times its wall limit a command may run before it is killed as hung. At or
// under the CPU count, or with no load figure or no CPU count, it is hangFactor. Above the CPU count
// it is hangFactor times the load over the CPU count, at most hangCap times hangFactor.
func (h hostLoad) hangMultiple() float64 {
	if !h.void() {
		return hangFactor
	}
	return hangFactor * min(h.load/float64(h.cpus), hangCap)
}

// hangWords ends the hung line: the multiple used, then the load and the CPU count it was read on,
// and, above the CPU count, how the multiple came from them.
func (h hostLoad) hangWords(multiple float64) string {
	s := fmt.Sprintf("which is %s times its wall limit, and its tree was killed%s",
		strconv.FormatFloat(math.Round(multiple*10)/10, 'f', -1, 64), h.words())
	if h.void() {
		s += fmt.Sprintf(": above the CPU count, %d times the load over the CPU count", hangFactor)
		if h.load/float64(h.cpus) > hangCap {
			s += fmt.Sprintf(", capped at %d", hangFactor*hangCap)
		}
	}
	return s
}

// words is the load and the CPU count as facts at the end of the CPU line.
func (h hostLoad) words() string {
	switch {
	case h.err != nil:
		return "; " + unreadable(h.err)
	case h.cpus <= 0:
		return fmt.Sprintf("; load %.1f, CPU count unknown", h.load)
	}
	return fmt.Sprintf("; load %.1f%s", h.load, onCPUs(h.cpus))
}

// voidWords is the void line's reason.
func (h hostLoad) voidWords() string {
	return fmt.Sprintf("time void: load %.1f on %d CPUs", h.load, h.cpus)
}

// onCPUs is the CPU count as a fact at the end of a load line, or nothing when the source gave none.
func onCPUs(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return ", on 1 CPU"
	}
	return fmt.Sprintf(", on %d CPUs", n)
}

// ErrNoLoadAverage is a system that has no load average (Windows).
var ErrNoLoadAverage = errors.New("no load average")

// unreadable says why the load is unknown. For a system with no load average the reason is go-proc's
// own refusal, which HostLoad wraps after ErrNoLoadAverage; the message names no system.
func unreadable(err error) string {
	if errors.Is(err, ErrNoLoadAverage) {
		if err != ErrNoLoadAverage {
			return "load unknown: " + strings.TrimPrefix(err.Error(), ErrNoLoadAverage.Error()+": ")
		}
		return "load unknown"
	}
	return "the load cannot be read: " + err.Error()
}

// HostLoad reads the load average over window minutes (1, 5 or 15) through go-proc/load, with
// the CPU count it gives (Reading.CPUs). A
// system that has none, or one that cannot be read, gives an error that matches
// ErrNoLoadAverage (Windows), with go-proc's own words after it, so the load is unknown there
// and excuses nothing.
func HostLoad(ctx context.Context, window int) (float64, int, error) {
	r, err := load.Read()
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %w", ErrNoLoadAverage, err)
	}
	switch window {
	case 5:
		return r.Five, r.CPUs, nil
	case 15:
		return r.Fifteen, r.CPUs, nil
	}
	return r.One, r.CPUs, nil
}
