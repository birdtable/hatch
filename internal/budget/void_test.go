package budget

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// usedByTheTier is the CPU time every row here is judged on: over burn-over's 0 s and under
// burn-under's 100 s. The tree's real reading is left to cpu_test.go: on Windows a helper's CPU reads 0
// under the clock tick (about 15.6 ms), and a row that judged it would flake.
const usedByTheTier = 2 * time.Second

// judgeCPUAt runs the tier's command under --cpu as judgeCPU does, with the load the source gives
// in place of the test machine's, and usedByTheTier as the CPU its tree used: no row here reads the
// machine it runs on. The command still runs, so a row may read what it leaves.
func judgeCPUAt(t *testing.T, at LoadSource, tier string, command []string) (int, string, string) {
	t.Helper()
	old := newMeterFor
	t.Cleanup(func() { newMeterFor = old })
	newMeterFor = func() (meter, error) {
		return func() (time.Duration, error) { return usedByTheTier, nil }, nil
	}
	now := time.Now()
	args := []string{"--cpu", "--cpu-row", cpuRow, "--budgets", cpuFile(t), "--row", gateRow, "--prefix", "tier-", "--tier", tier,
		"--since", strconv.Itoa(int(now.Unix()))}
	args = append(args, command...)
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, now, at, &out, &errb)
	return code, out.String(), errb.String()
}

// A CPU time over budget at a load above the CPU count is void: the run passes on its members,
// and the line says why, with the time measured. burn-over has a CPU limit of 0 s, so
// every command is over it.
func TestOverBudgetAboveTheCPUCountIsVoidAndPasses(t *testing.T) {
	code, out, errb := judgeCPUAt(t, onCPUsLoad(27.5, 15.0), "burn-over", helper("mark", t.TempDir()+"/m"))
	if code != exitDone || errb != "" ||
		!strings.Contains(out, "; load 27.5, on 15 CPUs\n") ||
		!strings.Contains(out, "s of CPU, over 0 s: time void: load 27.5 on 15 CPUs; the result is its members'\n") {
		t.Fatalf("code %d\nstdout: %s\nstderr: %s", code, out, errb)
	}
}

// At or under the CPU count, an overrun is red as it always was, and the load still prints.
func TestOverBudgetAtOrUnderTheCPUCountIsRed(t *testing.T) {
	for _, l := range []float64{15, 14.9, 0} {
		code, out, errb := judgeCPUAt(t, onCPUsLoad(l, 15), "burn-over", helper("mark", t.TempDir()+"/m"))
		want := "; load " + strconv.FormatFloat(l, 'f', 1, 64) + ", on 15 CPUs\n"
		if code != exitFailed || !strings.Contains(errb, "tier-burn-over is over its CPU budget") ||
			strings.Contains(out, "void") || !strings.Contains(out, want) {
			t.Fatalf("load %g: code %d\nstdout: %s\nstderr: %s", l, code, out, errb)
		}
	}
}

// A member that fails is red at any load: the void covers the time, never the members.
func TestRedMembersAreRedAtAnyLoad(t *testing.T) {
	for _, l := range []float64{0, 15, 27.5, 1000} {
		for _, tier := range []string{"burn-over", "burn-under"} {
			code, out, errb := judgeCPUAt(t, onCPUsLoad(l, 15), tier, helper("fail"))
			if code != exitFailed || !strings.Contains(errb, "the command exited 7") || strings.Contains(out, "void") {
				t.Fatalf("load %g, %s: code %d\nstdout: %s\nstderr: %s", l, tier, code, out, errb)
			}
		}
	}
}

// With no load figure, or no CPU count, an overrun is judged as it always was, and the line says
// which figure is missing.
func TestNoLoadFigureIsJudgedAsBefore(t *testing.T) {
	for _, c := range []struct {
		name string
		at   LoadSource
		says string
	}{
		{"no load average", unknown, "; load unknown: "},
		{"no CPU count", fixed(1000), "; load 1000.0, CPU count unknown\n"},
		{"a read that fails, whatever figures come with it", func(context.Context, int) (float64, int, error) {
			return 1000, 15, errors.New("the read failed")
		}, "; the load cannot be read: the read failed\n"},
	} {
		code, out, errb := judgeCPUAt(t, c.at, "burn-over", helper("mark", t.TempDir()+"/m"))
		if code != exitFailed || !strings.Contains(errb, "tier-burn-over is over its CPU budget") ||
			strings.Contains(out, "void") || !strings.Contains(out, c.says) {
			t.Fatalf("%s: code %d\nstdout: %s\nstderr: %s", c.name, code, out, errb)
		}
		code, out, errb = judgeCPUAt(t, c.at, "burn-under", helper("mark", t.TempDir()+"/m"))
		if code != exitDone || !strings.Contains(out, c.says) {
			t.Fatalf("%s, under: code %d\nstdout: %s\nstderr: %s", c.name, code, out, errb)
		}
	}
}

// The void reads the 1-minute load, whatever --window the caller names for its own load line.
func TestTheVoidReadsTheOneMinuteLoad(t *testing.T) {
	var windows []int
	spy := func(_ context.Context, w int) (float64, int, error) {
		windows = append(windows, w)
		if w == 1 {
			return 30, 15, nil
		}
		return 1, 15, nil
	}
	code, out, errb := judgeCPUAt(t, spy, "burn-over", append([]string{"--window", "15"}, helper("mark", t.TempDir()+"/m")...))
	if code != exitDone || !strings.Contains(out, "time void: load 30.0 on 15 CPUs") || len(windows) != 2 || windows[0] != 1 || windows[1] != 15 {
		t.Fatalf("code %d, windows %v\nstdout: %s\nstderr: %s", code, windows, out, errb)
	}
}

// The load is read just before the timed run starts, never at its end or during it: the run's own
// threads raise the load. Here the load is high only once the command has run, as the
// mark it leaves says, so the overrun is judged at the low load before it and is red.
func TestALoadHighOnlyAfterTheStartDoesNotVoid(t *testing.T) {
	mark := t.TempDir() + "/m"
	var reads []float64
	after := func(context.Context, int) (float64, int, error) {
		l := 0.5
		if _, err := os.Stat(mark); err == nil {
			l = 1000
		}
		reads = append(reads, l)
		return l, 15, nil
	}
	code, out, errb := judgeCPUAt(t, after, "burn-over", helper("mark", mark))
	if code != exitFailed || !strings.Contains(errb, "tier-burn-over is over its CPU budget") ||
		strings.Contains(out, "void") || !strings.Contains(out, "; load 0.5, on 15 CPUs\n") ||
		len(reads) != 1 || reads[0] != 0.5 {
		t.Fatalf("code %d, reads %v\nstdout: %s\nstderr: %s", code, reads, out, errb)
	}
}
