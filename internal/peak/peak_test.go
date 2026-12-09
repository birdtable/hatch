package peak

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// helperVar makes the test binary act as the program a run measures: it holds PEAK_MB of touched
// memory for PEAK_HOLD_MS, after starting PEAK_CHILDREN copies of itself that do the same.
const helperVar = "PEAK_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperVar) != "" {
		helper()
		return
	}
	os.Exit(m.Run())
}

func helper() {
	mb, _ := strconv.Atoi(os.Getenv("PEAK_MB"))
	hold, _ := strconv.Atoi(os.Getenv("PEAK_HOLD_MS"))
	children, _ := strconv.Atoi(os.Getenv("PEAK_CHILDREN"))
	env := slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "PEAK_CHILDREN=") })
	env = append(env, "PEAK_CHILDREN=0")
	var kids sync.WaitGroup
	for range children {
		kids.Go(func() {
			if _, err := proc.Run(context.Background(), proc.Cmd{Path: os.Args[0], Env: env, Timeout: time.Minute, MaxOutput: 1 << 20}); err != nil {
				os.Exit(3)
			}
		})
	}
	b := make([]byte, mb<<20)
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	time.Sleep(time.Duration(hold) * time.Millisecond)
	kids.Wait()
	if len(b) > 0 && b[0] != 1 {
		os.Exit(4)
	}
	os.Exit(0)
}

// program is what a run measures: this test binary as the helper, holding mb for hold, with children
// copies of it holding the same.
func program(t *testing.T, mb int, hold time.Duration, children int) []string {
	t.Helper()
	t.Setenv(helperVar, "1")
	t.Setenv("PEAK_MB", strconv.Itoa(mb))
	t.Setenv("PEAK_HOLD_MS", strconv.Itoa(int(hold.Milliseconds())))
	t.Setenv("PEAK_CHILDREN", strconv.Itoa(children))
	return []string{"--", os.Args[0]}
}

// peaked runs hatch peak with flags and the program, and gives its exit code and stderr.
func peaked(t *testing.T, ctx context.Context, prog []string, flags ...string) (int, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := Run(ctx, append(flags, prog...), &out, &errs)
	return code, errs.String()
}

type jsonOut struct {
	Limit   int64
	Peak    int64
	Over    bool
	Ended   string
	By_name []struct {
		Name  string
		Bytes int64
	}
	Samples []struct {
		Total     int64
		Processes []struct {
			PID   int
			Name  string
			Bytes int64
		}
	}
}

func readJSON(t *testing.T, file string) jsonOut {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var j jsonOut
	if err := json.Unmarshal(data, &j); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	return j
}

func TestLimitBelowThePeakExitsOne(t *testing.T) {
	prog := program(t, 200, 1500*time.Millisecond, 0)
	code, errs := peaked(t, t.Context(), prog, "--limit", "50MiB", "--every", "100ms")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, errs)
	}
	if !strings.Contains(errs, ": over") {
		t.Fatalf("the summary does not say over:\n%s", errs)
	}
}

func TestLimitAboveThePeakExitsZero(t *testing.T) {
	prog := program(t, 200, 1500*time.Millisecond, 0)
	code, errs := peaked(t, t.Context(), prog, "--limit", "4GiB", "--every", "100ms")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	if !strings.Contains(errs, ": within") {
		t.Fatalf("the summary does not say within:\n%s", errs)
	}
}

func TestNoLimitExitsZeroAndSaysNone(t *testing.T) {
	prog := program(t, 50, time.Second, 0)
	code, errs := peaked(t, t.Context(), prog, "--every", "100ms")
	if code != 0 || !strings.Contains(errs, "limit none") {
		t.Fatalf("exit %d, want 0 and %q:\n%s", code, "limit none", errs)
	}
}

func TestAProgramThatForksIsSummedWithItsChildren(t *testing.T) {
	prog := program(t, 100, 2500*time.Millisecond, 2)
	file := filepath.Join(t.TempDir(), "peak.json")
	code, errs := peaked(t, t.Context(), prog, "--every", "100ms", "--json", file)
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	j := readJSON(t, file)
	if j.Peak < 180<<20 {
		t.Errorf("peak %d MiB, want the two children's 200 MiB summed (180 MiB at least)", j.Peak>>20)
	}
	most := 0
	for _, s := range j.Samples {
		most = max(most, len(s.Processes))
	}
	if most < 3 {
		t.Errorf("no sample holds the parent and both children: the most is %d processes", most)
	}
}

func TestEachProcessNameHasItsPeak(t *testing.T) {
	prog := program(t, 100, 1500*time.Millisecond, 0)
	file := filepath.Join(t.TempDir(), "peak.json")
	if code, errs := peaked(t, t.Context(), prog, "--every", "100ms", "--json", file); code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	for _, n := range readJSON(t, file).By_name {
		if strings.HasPrefix(n.Name, "peak.test") && n.Bytes >= 90<<20 {
			return
		}
	}
	t.Fatalf("no process named for the test binary holds its 100 MiB: %+v", readJSON(t, file).By_name)
}

func TestForEndsTheRunNormally(t *testing.T) {
	prog := program(t, 50, time.Minute, 0)
	start := time.Now()
	code, errs := peaked(t, t.Context(), prog, "--every", "100ms", "--for", "1s", "--limit", "4GiB")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatalf("the run took %v: --for did not end it", time.Since(start))
	}
	if !strings.Contains(errs, "ended at --for") || !strings.Contains(errs, "hatch peak: peak ") {
		t.Fatalf("no summary of a run ended at --for:\n%s", errs)
	}
}

func TestAnInterruptEndsTheRunNormally(t *testing.T) {
	prog := program(t, 50, time.Minute, 0)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	code, errs := peaked(t, ctx, prog, "--every", "100ms", "--limit", "4GiB")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	if !strings.Contains(errs, "ended by an interrupt") || !strings.Contains(errs, "hatch peak: peak ") {
		t.Fatalf("no summary of an interrupted run:\n%s", errs)
	}
}

func TestJSONHoldsEverySampleTheRunPrinted(t *testing.T) {
	prog := program(t, 50, 1500*time.Millisecond, 0)
	file := filepath.Join(t.TempDir(), "peak.json")
	code, errs := peaked(t, t.Context(), prog, "--every", "100ms", "--limit", "4GiB", "--json", file)
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	lines := strings.Count(errs, "hatch peak: sample ")
	j := readJSON(t, file)
	if lines < 3 || len(j.Samples) != lines {
		t.Fatalf("%d sample lines on stderr and %d samples in the file, want the same, 3 or more:\n%s", lines, len(j.Samples), errs)
	}
	if j.Limit != 4<<30 || j.Over {
		t.Errorf("the file holds limit %d over %v, want %d over false", j.Limit, j.Over, int64(4)<<30)
	}
}

// go-proc samples as the run starts, but a program that ends at once may be gone before that sample reads a figure
// for it, or before the sample is taken at all. Either answer is whole: exit 0 with a first sample that holds a
// figure, or exit 2 saying the set could not be read, with the first sample's own line when one was taken. Never
// exit 0 with no sample, nor exit 2 without the reason.
//
// What it costs when this fails: a program that ends at once is either a run peak calls read when no figure was, or
// a refusal that does not say why. (The test asserted exit 0 and failed on one run in a few hundred, as
// seen on ubuntu-24.04-arm.)
func TestAProgramThatEndsAtOnceIsReadOrSaysItCould(t *testing.T) {
	prog := program(t, 0, 0, 0)
	for range 40 {
		code, errs := peaked(t, t.Context(), prog, "--every", "30s")
		read := code == 0 && strings.Contains(errs, "hatch peak: sample 1 ") && strings.Contains(errs, "hatch peak: peak ")
		unread := code == 2 && strings.Contains(errs, "hatch peak: the set could not be read: no sample holds a figure for any process")
		if !read && !unread {
			t.Fatalf("exit %d, want 0 with a first sample and a peak, or 2 with the set could not be read:\n%s", code, errs)
		}
	}
}

// A sample that was taken and holds no process is a run that could not be read, and its text still prints that sample.
func TestASampleOfNoProcessIsPrintedAndTheRunIsUnread(t *testing.T) {
	res := proc.Result{}
	res.Memory.Samples = []proc.MemorySample{{At: time.Now()}}
	r := summarize(res, map[int]string{}, config{}, "")
	if !r.unread {
		t.Fatalf("a sample with no process is read, text:\n%s", r.text())
	}
	for _, want := range []string{"hatch peak: sample 1 ", "0.0 MiB in 0 processes", "the set could not be read"} {
		if !strings.Contains(r.text(), want) {
			t.Errorf("the text lacks %q:\n%s", want, r.text())
		}
	}
	if strings.Contains(r.text(), "give a smaller --every") {
		t.Errorf("a run that took a sample is told its program ended before the first one:\n%s", r.text())
	}
}

func TestARunWithNoSampleReadIsExitedTwoBySummary(t *testing.T) {
	r := summarize(proc.Result{}, map[int]string{}, config{}, "")
	if !r.unread || !strings.Contains(r.text(), "could not be read") {
		t.Fatalf("no sample is read as %v, text:\n%s", r.unread, r.text())
	}
}

func TestARefusedCommandLineExitsTwoAndSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no dash dash", []string{"--limit", "1MiB", os.Args[0]}, "no -- before the program"},
		{"no program", []string{"--"}, "no program after --"},
		{"a limit of zero", []string{"--limit", "0", "--", os.Args[0]}, "above zero"},
		{"a limit with no unit it knows", []string{"--limit", "10XB", "--", os.Args[0]}, "not a size"},
		{"a limit that is not whole", []string{"--limit", "1.5GiB", "--", os.Args[0]}, "not a size"},
		{"an interval under the floor", []string{"--every", "10ms", "--", os.Args[0]}, "give 50ms or more"},
		{"a negative --for", []string{"--for", "-1s", "--", os.Args[0]}, "--for is negative"},
		{"a pid and a program", []string{"--pid", "1", "--", os.Args[0]}, "--pid or a program after --, not both"},
		{"a pid of zero", []string{"--pid", "0"}, "--pid must be above zero"},
		{"a negative pid", []string{"--pid", "-4"}, "--pid must be above zero"},
		{"a pid no process has", []string{"--pid", "2147480000"}, "no process 2147480000"},
		{"a program that is not there", []string{"--", filepath.Join(t.TempDir(), "no-such-program")}, "not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errs bytes.Buffer
			code := Run(t.Context(), tc.args, &out, &errs)
			if code != 2 || !strings.Contains(errs.String(), tc.want) {
				t.Fatalf("exit %d, want 2 and %q:\n%s", code, tc.want, errs.String())
			}
		})
	}
}

func TestALimitTakesBinaryAndDecimalUnits(t *testing.T) {
	for _, limit := range []string{"300MiB", "2GiB", "5MB", "1GB", "4096", "64KiB"} {
		t.Run(limit, func(t *testing.T) {
			prog := program(t, 0, 200*time.Millisecond, 0)
			var out, errs bytes.Buffer
			if code := Run(t.Context(), append([]string{"--limit", limit, "--every", "50ms"}, prog...), &out, &errs); code == 2 && strings.Contains(errs.String(), "not a size") {
				t.Fatalf("%s is refused:\n%s", limit, errs.String())
			}
		})
	}
}

// sample is one tick of a run, by pid.
func sample(total int64, by map[int]int64) proc.MemorySample {
	return proc.MemorySample{At: time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC), Bytes: by, Total: total}
}

const meg = 1 << 20

func TestAProcessNameIsSummedWithinASample(t *testing.T) {
	res := proc.Result{Memory: proc.Memory{
		Samples: []proc.MemorySample{sample(150*meg, map[int]int64{1: 100 * meg, 2: 50 * meg})},
		Peak:    150 * meg,
	}}
	text := summarize(res, map[int]string{1: "WebContent", 2: "WebContent"}, config{}, "").text()
	if !strings.Contains(text, "WebContent 150.0 MiB") {
		t.Fatalf("two helpers of one name are not one figure:\n%s", text)
	}
}

func TestEachNameHasItsOwnPeakAcrossSamples(t *testing.T) {
	res := proc.Result{Memory: proc.Memory{
		Samples: []proc.MemorySample{
			sample(310*meg, map[int]int64{1: 300 * meg, 2: 10 * meg}),
			sample(210*meg, map[int]int64{1: 10 * meg, 2: 200 * meg}),
		},
		Peak: 310 * meg,
	}}
	text := summarize(res, map[int]string{1: "app", 2: "WebContent"}, config{}, "").text()
	for _, want := range []string{"app 300.0 MiB", "WebContent 200.0 MiB", "peak 310.0 MiB", "(sample 1 of 2)"} {
		if !strings.Contains(text, want) {
			t.Errorf("the summary lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "app 300.0") > strings.Index(text, "WebContent 200.0") {
		t.Errorf("the names are not largest first:\n%s", text)
	}
}

func TestAProcessWithNoNameShowsItsPid(t *testing.T) {
	res := proc.Result{Memory: proc.Memory{Samples: []proc.MemorySample{sample(10*meg, map[int]int64{4242: 10 * meg})}, Peak: 10 * meg}}
	if text := summarize(res, map[int]string{}, config{}, "").text(); !strings.Contains(text, "pid 4242 10.0 MiB") {
		t.Fatalf("a helper that ended before the lookup has no pid shown:\n%s", text)
	}
}

func TestTheSummaryReadsTheLimit(t *testing.T) {
	over := proc.Result{Memory: proc.Memory{Samples: []proc.MemorySample{sample(400*meg, map[int]int64{1: 400 * meg})}, Peak: 400 * meg, Over: true}}
	if text := summarize(over, nil, config{limit: 300 * meg}, "").text(); !strings.Contains(text, "limit 300.0 MiB: over") {
		t.Errorf("over is not said:\n%s", text)
	}
	within := proc.Result{Memory: proc.Memory{Samples: []proc.MemorySample{sample(100*meg, map[int]int64{1: 100 * meg})}, Peak: 100 * meg}}
	if text := summarize(within, nil, config{limit: 300 * meg}, "").text(); !strings.Contains(text, "limit 300.0 MiB: within") {
		t.Errorf("within is not said:\n%s", text)
	}
}

func TestAProgramThatIsNotItsOwnResponsibleProcessSaysHelpersAreNotCounted(t *testing.T) {
	for _, tc := range []struct {
		responsible int
		says        bool
	}{{0, false}, {4242, true}, {-1, true}} {
		res := proc.Result{Memory: proc.Memory{Samples: []proc.MemorySample{sample(10*meg, map[int]int64{1: 10 * meg})}, Peak: 10 * meg, Responsible: tc.responsible}}
		text := summarize(res, nil, config{}, "").text()
		if got := strings.Contains(text, "helpers are not counted"); got != tc.says {
			t.Errorf("responsible %d: says helpers are not counted %v, want %v:\n%s", tc.responsible, got, tc.says, text)
		}
	}
}

// held is memory this test process touches, so that a run attached to it has something to read.
func held(t *testing.T, mb int) []byte {
	t.Helper()
	b := make([]byte, mb<<20)
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	t.Cleanup(func() { _ = b[0] })
	return b
}

func TestPidSamplesARunningProcessAgainstALimit(t *testing.T) {
	_ = held(t, 120)
	pid := strconv.Itoa(os.Getpid())
	for _, tc := range []struct {
		limit string
		code  int
		want  string
	}{{"50MiB", 1, ": over"}, {"4GiB", 0, ": within"}, {"", 0, "limit none"}} {
		t.Run("limit "+tc.limit, func(t *testing.T) {
			flags := []string{"--pid", pid, "--every", "100ms", "--for", "700ms"}
			if tc.limit != "" {
				flags = append(flags, "--limit", tc.limit)
			}
			code, errs := peaked(t, t.Context(), nil, flags...)
			if code != tc.code || !strings.Contains(errs, tc.want) {
				t.Fatalf("exit %d, want %d and %q:\n%s", code, tc.code, tc.want, errs)
			}
			if n := strings.Count(errs, "hatch peak: sample "); n < 2 {
				t.Errorf("%d sample lines, want 2 or more:\n%s", n, errs)
			}
			if !strings.Contains(errs, "the sampling was ended at --for") {
				t.Errorf("the summary does not say how it ended:\n%s", errs)
			}
		})
	}
}

func TestPidWritesEverySampleToTheJSONFile(t *testing.T) {
	_ = held(t, 60)
	file := filepath.Join(t.TempDir(), "peak.json")
	code, errs := peaked(t, t.Context(), nil, "--pid", strconv.Itoa(os.Getpid()), "--every", "100ms", "--for", "600ms", "--json", file)
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, errs)
	}
	lines := strings.Count(errs, "hatch peak: sample ")
	if j := readJSON(t, file); lines < 2 || len(j.Samples) != lines || j.Ended != "for" {
		t.Fatalf("%d sample lines and %d samples in the file, ended %q:\n%s", lines, len(j.Samples), j.Ended, errs)
	}
}

func TestAnInterruptEndsAnAttachedSamplingNormally(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	code, errs := peaked(t, ctx, nil, "--pid", strconv.Itoa(os.Getpid()), "--every", "100ms")
	if code != 0 || !strings.Contains(errs, "the sampling was ended by an interrupt") {
		t.Fatalf("exit %d, want 0 and an interrupt:\n%s", code, errs)
	}
}

func TestAnAttachedProcessThatEndedIsSaidToHaveEnded(t *testing.T) {
	res := proc.Result{Memory: proc.Memory{Samples: []proc.MemorySample{sample(10*meg, map[int]int64{4242: 10 * meg})}, Peak: 10 * meg}}
	text := summarize(res, map[int]string{4242: "app"}, config{pid: 4242}, "").text()
	if !strings.Contains(text, "process 4242 ended") {
		t.Fatalf("the summary does not say the process ended:\n%s", text)
	}
}
