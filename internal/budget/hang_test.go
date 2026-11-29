package budget

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The hang guard's multiple, from the load read before the run: the usual one at or under the CPU
// count and with no load figure, scaled by load over CPUs above it, and capped at four times the usual.
// Every load and CPU count is injected; no row reads the machine it runs on.
func TestTheHangMultipleScalesWithTheLoadAboveTheCPUCount(t *testing.T) {
	for _, row := range []struct {
		name string
		at   LoadSource
		want float64
	}{
		{"load under the CPUs", onCPUsLoad(7.5, 15), 10},
		{"load at the CPUs", onCPUsLoad(15, 15), 10},
		{"load at twice the CPUs", onCPUsLoad(30, 15), 20},
		{"load at 2.5 times the CPUs", onCPUsLoad(25, 10), 25},
		{"load at four times the CPUs", onCPUsLoad(60, 15), 40},
		{"load at ten times the CPUs", onCPUsLoad(150, 15), 40},
		{"no load figure", unknown, 10},
		{"a load that cannot be read", func(context.Context, int) (float64, int, error) { return 0, 0, errors.New("no reading") }, 10},
		{"no CPU count", fixed(150), 10},
	} {
		t.Run(row.name, func(t *testing.T) {
			if got := readHost(context.Background(), row.at).hangMultiple(); got != row.want {
				t.Fatalf("got %v, want %v", got, row.want)
			}
		})
	}
}

// The tier is killed at the deadline for that multiple, and the hung line states the multiple, the
// load and the CPU count, and how the multiple came from them.
func TestTheHungLineStatesTheLoadTheCPUsAndTheMultiple(t *testing.T) {
	for _, row := range []struct {
		name     string
		at       LoadSource
		multiple float64
		line     string
	}{
		{"under", onCPUsLoad(7.5, 15), 10,
			"hatch budget: tier-sleep: hung: still running at 300ms, which is 10 times its wall limit, and its tree was killed; load 7.5, on 15 CPUs\n"},
		{"twice", onCPUsLoad(30, 15), 20,
			"hatch budget: tier-sleep: hung: still running at 300ms, which is 20 times its wall limit, and its tree was killed; load 30.0, on 15 CPUs: above the CPU count, 10 times the load over the CPU count\n"},
		{"a fraction", onCPUsLoad(55, 15), 10 * 55.0 / 15,
			"hatch budget: tier-sleep: hung: still running at 300ms, which is 36.7 times its wall limit, and its tree was killed; load 55.0, on 15 CPUs: above the CPU count, 10 times the load over the CPU count\n"},
		{"ten times", onCPUsLoad(150, 15), 40,
			"hatch budget: tier-sleep: hung: still running at 300ms, which is 40 times its wall limit, and its tree was killed; load 150.0, on 15 CPUs: above the CPU count, 10 times the load over the CPU count, capped at 40\n"},
		{"no load", unknown, 10,
			"hatch budget: tier-sleep: hung: still running at 300ms, which is 10 times its wall limit, and its tree was killed; load unknown: "},
	} {
		t.Run(row.name, func(t *testing.T) {
			old := hangAfter
			t.Cleanup(func() { hangAfter = old })
			var gotLimit, gotMultiple float64
			hangAfter = func(limit, multiple float64) time.Duration {
				gotLimit, gotMultiple = limit, multiple
				return 300 * time.Millisecond
			}
			code, out, errb := judgeCPUAt(t, row.at, "sleep", helper("hang"))
			if code != exitFailed || gotLimit != 1000 || gotMultiple != row.multiple || !strings.HasPrefix(errb, row.line) || strings.Contains(out, "used") {
				t.Fatalf("code %d, limit %v, multiple %v\nstdout: %s\nstderr: %s", code, gotLimit, gotMultiple, out, errb)
			}
		})
	}
}
