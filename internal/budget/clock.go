package budget

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// clockVar names the control file the hang guard gives the command it times, in this variable. The file is
// the command's to append to, a line at a time: "wait <who>" says the command is waiting for something that is
// not its own work (a slot another job holds, say), and "go" says the wait is over. The guard's clock does not run
// while a wait is open, so a tier is not killed as hung for queueing. hatch knows no slot or queue: the waiter says
// so, and a command that writes no line is judged as it always was.
//
// A command that writes "wait" and never "go" turns its own hang guard off from that line on, and is reported so.
const clockVar = "HATCH_BUDGET_CLOCK"

// clockPoll is how often the guard reads the control file and its clock; a row replaces it.
var clockPoll = 100 * time.Millisecond

// tierCeiling is the longest a tier may run, the Timeout of its run in go-proc: the hang guard ends a tier
// long before it, and a wait has no limit of its own from the guard, so this is only a bound go-proc requires.
const tierCeiling = 30 * 24 * time.Hour

// errHung is the cause the guard cancels a run with when the clock passes its deadline.
var errHung = errors.New("the hang guard's deadline passed")

// wait is one wait a command said it was in.
type wait struct {
	who    string
	length time.Duration
	opened bool // still open when the command ended: it wrote no "go"
}

// clock is the hang guard's clock for one run: the time the run has been going, less the waits its command
// said it was in. The command's lines are read at the poll, so a wait is counted from the poll that saw it.
type clock struct {
	path    string
	limit   time.Duration
	started time.Time
	lines   int // complete lines of the file already read
	open    *wait
	since   time.Time
	spent   time.Duration // the length of the waits already over
	waits   []wait
}

// newClock makes the control file for a run that is hung at limit of its own time.
func newClock(limit time.Duration, started time.Time) (*clock, error) {
	f, err := os.CreateTemp("", "hatch-budget-clock-*")
	if err != nil {
		return nil, fmt.Errorf("the control file of the hang guard cannot be made: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return &clock{path: f.Name(), limit: limit, started: started}, nil
}

// tick reads what the command has written and says whether the run is hung at now: its own time, less its waits,
// is past the limit, and no wait is open.
func (c *clock) tick(now time.Time) bool {
	data, err := os.ReadFile(c.path)
	if err == nil {
		if end := bytes.LastIndexByte(data, '\n'); end >= 0 {
			lines := strings.Split(string(data[:end]), "\n")
			for _, line := range lines[min(c.lines, len(lines)):] {
				c.read(strings.TrimSpace(line), now)
			}
			c.lines = len(lines)
		}
	}
	return c.open == nil && now.Sub(c.started)-c.spent > c.limit
}

// read takes one line of the file at now. A "wait" while one is open and a "go" with none open say nothing new.
func (c *clock) read(line string, now time.Time) {
	switch who, isWait := strings.CutPrefix(line, "wait"); {
	case isWait && c.open == nil && (who == "" || who[0] == ' '):
		who = strings.TrimSpace(who)
		if who == "" {
			who = "something it did not name"
		}
		c.open, c.since = &wait{who: who}, now
	case line == "go" && c.open != nil:
		c.open.length = now.Sub(c.since)
		c.spent += c.open.length
		c.waits, c.open = append(c.waits, *c.open), nil
	}
}

// finish gives the waits of the run at its end at now: one still open is counted to now, and says so.
func (c *clock) finish(now time.Time) []wait {
	if c.open != nil {
		c.open.length, c.open.opened = now.Sub(c.since), true
		c.waits, c.open = append(c.waits, *c.open), nil
	}
	return c.waits
}

// watch ticks the clock until ctx ends or the run is hung, which it ends by cancel with errHung.
func (c *clock) watch(ctx context.Context, cancel context.CancelCauseFunc) {
	t := time.NewTicker(clockPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if c.tick(now) {
				cancel(errHung)
				return
			}
		}
	}
}

// remove deletes the control file.
func (c *clock) remove() { os.Remove(c.path) }

// waitedWords is the words after a hung line when the command waited: how long the guard did not count, and
// for whom.
func waitedWords(waits []wait) string {
	if len(waits) == 0 {
		return ""
	}
	var total time.Duration
	who := make([]string, 0, len(waits))
	for _, w := range waits {
		total += w.length
		who = append(who, w.who)
	}
	return fmt.Sprintf("; %s of waiting for %s was not counted", total.Round(time.Millisecond), strings.Join(who, ", "))
}

// reportWaits prints a line for each wait of the run, on its own: who waited, and how long. A wait with no "go"
// before the command ended is said to have turned the hang guard off.
func reportWaits(w io.Writer, id string, waits []wait) {
	for _, x := range waits {
		if x.opened {
			fmt.Fprintf(w, "budget: %s waited %s for %s, and the command ended with no go: its hang guard did not run from that wait on\n", id, x.length.Round(time.Millisecond), x.who)
			continue
		}
		fmt.Fprintf(w, "budget: %s waited %s for %s: the hang guard did not count it\n", id, x.length.Round(time.Millisecond), x.who)
	}
}
