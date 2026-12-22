package budget

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// quickClock polls the control file every 10 ms and kills a tier as hung at the limit given, for the rest of the row.
func quickClock(t *testing.T, limit time.Duration) {
	t.Helper()
	oldPoll, oldAfter := clockPoll, hangAfter
	t.Cleanup(func() { clockPoll, hangAfter = oldPoll, oldAfter })
	clockPoll = 10 * time.Millisecond
	hangAfter = func(float64, float64) time.Duration { return limit }
}

// A command that says it waits is not hung while it does: here the wait runs for 5 s against a hang guard of 4 s,
// and the command then runs 100 ms on. The wait is reported on a line of its own, who waited and how long, and the
// tier passes.
//
// What it costs when this fails: a push that queues for a slot another job holds is killed as hung, at any load,
// with none of its tests reached.
func TestACommandThatSaysItWaitsIsNotHungWhileItDoes(t *testing.T) {
	// The limit is far over the command's own time, which the guard does count: its start under -race on a loaded
	// Windows runner took 1.5 s, and 100 ms after it. It is still under the wait, so a guard that counted the wait
	// would kill the command at 4 s.
	quickClock(t, 4*time.Second)
	code, out, errb := judgeCPUAt(t, onCPUsLoad(7.5, 15), "burn-under", helper("waits", "slot-holder", "5000", "100"))
	if code != exitDone || errb != "" ||
		!regexp.MustCompile(`budget: tier-burn-under waited [0-9.]+s for slot-holder: the hang guard did not count it\n`).MatchString(out) {
		t.Fatalf("code %d\nstdout: %s\nstderr: %s", code, out, errb)
	}
}

// A hang inside the tier is still caught after the wait: the command says it is over waiting and then runs on, and
// is killed as hung at the guard's limit of its own time, with the wait named.
//
// What it costs when this fails: a tier that hangs after its slot is taken runs for ever and holds the slot.
func TestAHangAfterTheWaitIsStillCaught(t *testing.T) {
	// The guard counts the command's start too, so the limit leaves it the room the test above gives.
	quickClock(t, 4*time.Second)
	code, _, errb := judgeCPUAt(t, onCPUsLoad(7.5, 15), "burn-under", helper("waits", "slot-holder", "1000", "60000"))
	if code != exitFailed || !strings.Contains(errb, "hung: still running at 4s") ||
		!strings.Contains(errb, "of waiting for slot-holder was not counted") {
		t.Fatalf("code %d, want %d with the hang and the wait named\nstderr: %s", code, exitFailed, errb)
	}
}

// A command that says it waits and never says it is over has no hang guard from then on, and the report says so:
// the trade the guard makes to leave a wait with no limit of its own.
//
// What it costs when this fails: the wait that never ends is either killed as hung, which the guard leaves to the
// waiter, or passes with nothing said about the guard it turned off.
func TestAWaitWithNoGoTurnsTheHangGuardOffAndSaysSo(t *testing.T) {
	// The wait is longer than the limit, so the run passes only with the guard off.
	quickClock(t, 4*time.Second)
	code, out, errb := judgeCPUAt(t, onCPUsLoad(7.5, 15), "burn-under", helper("waits", "queue", "5000", "0", "nogo"))
	if code != exitDone || errb != "" || !strings.Contains(out, " for queue, and the command ended with no go: its hang guard did not run from that wait on\n") {
		t.Fatalf("code %d\nstdout: %s\nstderr: %s", code, out, errb)
	}
}

// The clock reads the control file a complete line at a time, and counts a wait from the poll that saw it: an open
// wait is no deadline, a "go" with no wait and a second "wait" say nothing, and a line with no end is not read yet.
func TestTheClockReadsTheControlFileByCompleteLines(t *testing.T) {
	file := filepath.Join(t.TempDir(), "clock")
	t0 := time.Now()
	c := &clock{path: file, limit: 10 * time.Second, started: t0}
	write := func(s string) {
		t.Helper()
		f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.WriteString(s)
	}
	for _, step := range []struct {
		name  string
		add   string
		at    time.Duration
		hung  bool
		spent time.Duration
	}{
		{"a go with no wait before it", "go\n", 1 * time.Second, false, 0},
		{"a wait with no end of line", "wait half", 2 * time.Second, false, 0},
		{"the line ended: the wait is open from this poll", "-a-line\n", 3 * time.Second, false, 0},
		{"a second wait while one is open", "wait other\n", 20 * time.Second, false, 0},
		{"the go: 22 s of wait, counted from the poll that saw it, and 3 s of the run's own", "go\n", 25 * time.Second, false, 22 * time.Second},
		{"11 s of its own time, past the limit of 10 s", "", 33 * time.Second, true, 22 * time.Second},
	} {
		write(step.add)
		if got := c.tick(t0.Add(step.at)); got != step.hung || c.spent != step.spent {
			t.Fatalf("%s: hung %v, spent %v; want %v, %v", step.name, got, c.spent, step.hung, step.spent)
		}
	}
	if len(c.waits) != 1 || c.waits[0].who != "half-a-line" {
		t.Fatalf("waits %+v, want the one of half-a-line", c.waits)
	}
}
