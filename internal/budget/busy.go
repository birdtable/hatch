package budget

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-proc/load"
)

// busyReading is go-proc's, under a name Run can write where its parameter load hides the package.
type busyReading = load.BusyReading

// busyWindow is how long one read of the busy CPUs takes: five times go-proc's least window.
const busyWindow = 500 * time.Millisecond

// busySource reads how many CPUs were busy over a window: hostBusy, or in a test a planted reading.
type busySource func(ctx context.Context) (busyReading, error)

// hostBusy is go-proc's read of the busy CPUs of this machine.
func hostBusy(ctx context.Context) (busyReading, error) {
	r, err := load.Busy(ctx, busyWindow)
	if err != nil {
		return busyReading{}, fmt.Errorf("%w", err)
	}
	return r, nil
}

// busyKey holds, in a ctx, the read of the busy CPUs that stands in for hostBusy.
type busyKey struct{}

// busyReader is the read ctx carries, else this machine's.
func busyReader(ctx context.Context) busySource {
	if s, ok := ctx.Value(busyKey{}).(busySource); ok {
		return s
	}
	return hostBusy
}

// line writes one line of the budget's output.
func line(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, format+"\n", a...) //nolint:errcheck // a line for a reader: a failed write changes no verdict
}

// BusySample reads how many CPUs were busy over half a second and gives the text --busy-before takes,
// busy CPUs then all of them, as 7.6/8. go-proc/load reads this on Windows alone, and its error says so
// elsewhere.
func BusySample(ctx context.Context) (string, error) {
	r, err := busyReader(ctx)(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%.1f/%d", r.Busy, r.CPUs), nil
}

// parseBusy reads BusySample's text back.
func parseBusy(s string) (load.BusyReading, bool) {
	busy, cpus, _ := strings.Cut(s, "/")
	b, errB := strconv.ParseFloat(busy, 64)
	n, errN := strconv.Atoi(cpus)
	if errB != nil || errN != nil || n < 1 || math.IsNaN(b) || b < 0 || b > float64(n) {
		return load.BusyReading{}, false
	}
	return load.BusyReading{Busy: b, CPUs: n}, true
}

// keepsNoAverage says go-proc refused to read a load average. Every refusal of load.Read matches ErrNoAverage,
// so this holds for a system that keeps none (Windows) and for one whose load could not be read alike. The busy
// CPUs can stand in its place on Windows alone, where go-proc reads them.
func keepsNoAverage(err error) bool { return errors.Is(err, load.ErrNoAverage) }

// busyFigure is a reading in words. It is never called a load.
func busyFigure(r load.BusyReading) string {
	return fmt.Sprintf("%.1f of %d CPUs busy", r.Busy, r.CPUs)
}

// busyLoaded is Loaded for the busy CPUs: a sample counts when more than share of its CPUs were busy.
// before is nil when none was taken. The sample at the tier's end is read here, and only when when names
// it, so a tier that asks for no excuse pays for no read; a read that fails never counts.
func busyLoaded(ctx context.Context, before *load.BusyReading, share float64, when, noun string, stdout io.Writer) (loaded bool, which string) {
	over := func(r load.BusyReading) bool { return r.Busy > share*float64(r.CPUs) }
	var end load.BusyReading
	e := false
	if when != "before" {
		r, err := busyReader(ctx)(ctx)
		if err != nil {
			line(stdout, "budget: busy CPUs unknown: %v", err)
		} else {
			line(stdout, "budget: %s after %s", busyFigure(r), noun)
			end, e = r, over(r)
		}
	}
	b := when != "end" && before != nil && over(*before)
	if when == "before-and-end" && (!b || !e) {
		return false, ""
	}
	above := fmt.Sprintf(", above %g of them", share)
	switch {
	case b && e:
		return true, fmt.Sprintf("%s before %s and %.1f of %d after it%s", busyFigure(*before), noun, end.Busy, end.CPUs, above)
	case b:
		return true, fmt.Sprintf("%s before %s%s", busyFigure(*before), noun, above)
	case e:
		return true, fmt.Sprintf("%s after %s%s", busyFigure(end), noun, above)
	}
	return false, ""
}
