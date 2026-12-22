package budget

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// planted is a reading of 8 CPUs, or a refusal, in place of go-proc's, and the count of its reads.
func planted(busy float64, err error) (busySource, *int) {
	reads := new(int)
	return func(context.Context) (busyReading, error) {
		*reads++
		if err != nil {
			return busyReading{}, err
		}
		return busyReading{Busy: busy, CPUs: 8}, nil
	}, reads
}

// reading is a ctx that carries busy in place of the machine's read.
func reading(busy busySource) context.Context {
	return context.WithValue(context.Background(), busyKey{}, busy)
}

// tierOf runs the command on the tier-pre-push row, limit 180 s, which the tier has run for took seconds.
func tierOf(t *testing.T, took int, source LoadSource, busy busySource, extra ...string) (int, string, string) {
	t.Helper()
	now := time.Unix(1_000_000, 0)
	args := append([]string{"--budgets", file(t), "--row", gateRow, "--window", "1", "--noun", "the tier", "--excused", "not a floor", "--prefix", "tier-", "--tier", "pre-push", "--since", strconv.Itoa(int(now.Unix()) - took)}, extra...)
	var out, errb bytes.Buffer
	code := Run(reading(busy), args, now, source, &out, &errb)
	return code, out.String(), errb.String()
}

// over is a tier over its limit, with a --limit no busy CPUs could pass.
func over(t *testing.T, source LoadSource, busy busySource, extra ...string) (int, string, string) {
	t.Helper()
	return tierOf(t, 769, source, busy, append([]string{"--limit", "15"}, extra...)...)
}

// Where there is no load average, a tier over its limit on a busy machine is excused by the busy CPUs,
// and the line says which reading it was and never calls it a load.
func TestABusyMachineExcusesTheOverrun(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		when  string
		extra []string
		say   string
	}{
		{"before", []string{"--busy-before", "7.6/8"}, "over budget, not a floor: 7.6 of 8 CPUs busy before the tier, above 0.9 of them"},
		{"end", nil, "over budget, not a floor: 7.9 of 8 CPUs busy after the tier, above 0.9 of them"},
		{"either", nil, "over budget, not a floor: 7.9 of 8 CPUs busy after the tier, above 0.9 of them"},
		{"before-and-end", []string{"--busy-before", "7.6/8"}, "over budget, not a floor: 7.6 of 8 CPUs busy before the tier and 7.9 of 8 after it, above 0.9 of them"},
	} {
		t.Run(c.when, func(t *testing.T) {
			t.Parallel()
			busy, _ := planted(7.9, nil)
			code, out, errb := over(t, unknown, busy, append([]string{"--busy-share", "0.9", "--loaded-when", c.when}, c.extra...)...)
			if code != 0 || !strings.Contains(out, c.say) {
				t.Fatalf("exit %d, stdout lacks %q\nstdout: %s\nstderr: %s", code, c.say, out, errb)
			}
		})
	}
}

// A quiet machine is still red, at every value of --loaded-when, and so is one busy at exactly the share.
func TestAQuietMachineIsStillRed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		when   string
		before string
		end    float64
	}{
		{"before", "1.0/8", 7.9},
		{"before", "4.0/8", 1},
		{"end", "7.6/8", 1},
		{"end", "1.0/8", 4},
		{"either", "1.0/8", 1},
		{"before-and-end", "7.6/8", 1},
		{"before-and-end", "1.0/8", 7.9},
	} {
		busy, _ := planted(c.end, nil)
		code, out, errb := over(t, unknown, busy, "--busy-share", "0.5", "--loaded-when", c.when, "--busy-before", c.before)
		if code != 1 || strings.Contains(out, "is over budget") || !strings.Contains(errb, "over its budget") {
			t.Errorf("%s, before %s, end %g: exit %d\nstdout: %s\nstderr: %s", c.when, c.before, c.end, code, out, errb)
		}
	}
}

// Busy CPUs are judged by --busy-share alone: without it nothing is read and nothing is excused, whatever
// --limit and --load-before say.
func TestWithNoBusyShareTheBusyCPUsExcuseNothing(t *testing.T) {
	t.Parallel()
	busy, reads := planted(8, nil)
	code, out, errb := tierOf(t, 769, unknown, busy, "--limit", "1", "--loaded-when", "either", "--busy-before", "8.0/8")
	if code != 1 || *reads != 0 {
		t.Fatalf("exit %d, %d reads\nstdout: %s\nstderr: %s", code, *reads, out, errb)
	}
}

// A tier within its limit reads nothing, and still prints the sample from before it was given.
func TestAGreenTierPrintsTheSampleBeforeAndReadsNothing(t *testing.T) {
	t.Parallel()
	busy, reads := planted(8, nil)
	code, out, errb := tierOf(t, 1, unknown, busy, "--limit", "15", "--loaded-when", "either", "--busy-share", "0.9", "--busy-before", "7.6/8")
	if code != 0 || *reads != 0 || !strings.Contains(out, "budget: 7.6 of 8 CPUs busy before the tier\n") {
		t.Fatalf("exit %d, %d reads\nstdout: %s\nstderr: %s", code, *reads, out, errb)
	}
}

// A read go-proc refuses is unknown, with its words, and excuses nothing.
func TestARefusedBusyReadExcusesNothing(t *testing.T) {
	t.Parallel()
	busy, _ := planted(0, errors.New("load: CPUs busy: two processor groups"))
	code, out, errb := over(t, unknown, busy, "--busy-share", "0.9", "--loaded-when", "end")
	if code != 1 || !strings.Contains(out, "budget: busy CPUs unknown: load: CPUs busy: two processor groups\n") || !strings.Contains(errb, "load unknown") {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errb)
	}
}

// Where there is a load average, --busy-share and --busy-before change nothing, and neither does a
// load average that could not be read.
func TestTheBusyFlagsChangeNothingWhereThereIsALoadAverage(t *testing.T) {
	t.Parallel()
	broken := func(context.Context, int) (float64, int, error) { return 0, 0, errors.New("x") }
	for _, source := range []LoadSource{fixed(1), broken} {
		busy, reads := planted(8, nil)
		code, out, errb := over(t, source, busy, "--loaded-when", "either", "--busy-share", "0.1", "--busy-before", "8.0/8")
		if code != 1 || *reads != 0 || strings.Contains(out, "busy") {
			t.Fatalf("exit %d, %d reads\nstdout: %s\nstderr: %s", code, *reads, out, errb)
		}
	}
}

func TestBusyUsage(t *testing.T) {
	t.Parallel()
	rest := []string{"--window", "1", "--limit", "15", "--loaded-when", "before", "--noun", "x", "--excused", "y"}
	base := []string{"--budgets", file(t), "--row", gateRow, "--tier", "fast", "--since", "1"}
	bad := [][]string{
		{"--window", "1", "--busy-share", "0.9"},
		{"--busy-before", "1.0/8"},
	}
	for _, share := range []string{"0", "1", "-0.5", "2", "NaN"} {
		bad = append(bad, append([]string{"--busy-share", share}, rest...))
	}
	for _, before := range []string{"", "7.6", "7.6/0", "-1/8", "9/8", "NaN/8", "a/8", "1/b"} {
		bad = append(bad, append([]string{"--busy-before", before}, rest...))
	}
	for _, extra := range bad {
		var out, errb bytes.Buffer
		if code := Run(context.Background(), append(append([]string{}, base...), extra...), time.Now(), unknown, &out, &errb); code != exitUsage {
			t.Errorf("%q: exit %d\nstderr: %s", extra, code, errb.String())
		}
	}
}

// --busy prints what --busy-before takes, and fails with go-proc's words where the read does.
func TestBusyPrintsWhatBusyBeforeTakes(t *testing.T) {
	t.Parallel()
	busy, _ := planted(7.6, nil)
	var out, errb bytes.Buffer
	if code := Run(reading(busy), []string{"--busy"}, time.Now(), unknown, &out, &errb); code != 0 || out.String() != "7.6/8\n" {
		t.Fatalf("exit %d, %q, %q", code, out.String(), errb.String())
	}
	if r, ok := parseBusy(strings.TrimSpace(out.String())); !ok || r.Busy != 7.6 || r.CPUs != 8 {
		t.Fatalf("got %+v %v", r, ok)
	}
	busy, _ = planted(0, errors.New("words of go-proc"))
	out.Reset()
	if code := Run(reading(busy), []string{"--busy"}, time.Now(), unknown, &out, &errb); code != exitFailed || out.Len() != 0 || !strings.Contains(errb.String(), "words of go-proc") {
		t.Fatalf("exit %d, %q, %q", code, out.String(), errb.String())
	}
}

// The usage says what half a second can miss.
func TestTheUsageSaysWhatAHalfSecondSampleMisses(t *testing.T) {
	t.Parallel()
	flat := strings.Join(strings.Fields(usage), " ")
	for _, s := range []string{"it can catch a short peak, or miss a job that stopped just before", "before-and-end asks for both samples"} {
		if !strings.Contains(flat, s) {
			t.Errorf("the usage lacks %q", s)
		}
	}
}
