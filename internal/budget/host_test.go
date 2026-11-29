package budget

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/birdtable/go-proc/load"
)

// HostLoad reads the running system, on every system and with no skip, so a load that silently goes
// unknown fails wherever the row runs. On Linux and macOS the 1-minute load and the CPU count are both
// read and above zero, and each window is go-proc/load's own figure, within a unit, since the load
// drifts between two reads. Windows keeps no load average: there HostLoad gives the typed refusal,
// with go-proc's own inside it, never a figure and never an error of another kind. Which systems keep
// one is keepsALoadAverage, set by build tag, as the lint keeps runtime.GOOS out of the code.
func TestHostLoadReadsTheRunningSystem(t *testing.T) {
	if !keepsALoadAverage {
		_, _, err := HostLoad(context.Background(), 1)
		if !errors.Is(err, ErrNoLoadAverage) || !errors.Is(err, load.ErrNoAverage) {
			t.Fatalf("got %v, want the typed no-load-average refusal", err)
		}
		return
	}
	for _, window := range []int{1, 5, 15} {
		got, cpus, err := HostLoad(context.Background(), window)
		if err != nil {
			t.Fatalf("window %d: %v", window, err)
		}
		if window == 1 && (got <= 0 || cpus <= 0) {
			t.Fatalf("the 1-minute load %.2f on %d CPUs: both must be read and above zero", got, cpus)
		}
		r, err := load.Read()
		if err != nil {
			t.Fatal(err)
		}
		if cpus != r.CPUs {
			t.Fatalf("window %d: HostLoad says %d CPUs, load.Read %d", window, cpus, r.CPUs)
		}
		want := map[int]float64{1: r.One, 5: r.Five, 15: r.Fifteen}[window]
		if math.Abs(got-want) > 1 {
			t.Fatalf("window %d: HostLoad %.2f, load.Read %.2f", window, got, want)
		}
	}
}
