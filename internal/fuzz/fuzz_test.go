package fuzz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

// fixed is a lister that gives targets.
func fixed(targets ...Target) lister {
	return func(context.Context, string, []string) ([]Target, error) { return targets, nil }
}

// noLimit is a limiter that never ends a run on its own.
func noLimit(c context.Context, _ Target) (context.Context, context.CancelFunc) {
	return context.WithCancel(c)
}

func testPlan(jobs int) plan {
	return plan{dir: ".", pkgs: []string{"./..."}, fuzztime: "1m", jobs: jobs, cpus: 8}
}

// Every target is run once, never more than jobs at once, with the full fuzztime and the CPUs
// divided by jobs as its workers; a green run ends on its count line.
// Risk: a target left out, a pool past its limit, or the time divided among the targets.
func TestEveryTargetRunsAtMostJobsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		targets := []Target{{"FuzzA", "m/a"}, {"FuzzB", "m/a"}, {"FuzzC", "m/b"}, {"FuzzD", "m/c"}, {"FuzzE", "m/c"}}
		var mu sync.Mutex
		var ran []string
		running := 0
		release := make(chan struct{})
		run := func(_ context.Context, _ string, tg Target, fuzztime string, workers int) (string, error) {
			mu.Lock()
			running++
			ran = append(ran, tg.Name)
			mu.Unlock()
			<-release
			mu.Lock()
			running--
			mu.Unlock()
			if fuzztime != "1m" || workers != 4 {
				return "", fmt.Errorf("fuzztime %q, workers %d", fuzztime, workers)
			}
			return "fuzz: elapsed: 1m0s\n", nil
		}
		var out, errOut bytes.Buffer
		code := -1
		go func() {
			code = command(context.Background(), testPlan(2), fixed(targets...), run, noLimit, &out, &errOut)
		}()
		// Each time every goroutine is blocked, as many runs as the pool holds are running and no
		// more; then one is let go.
		for range targets {
			synctest.Wait()
			mu.Lock()
			n := running
			mu.Unlock()
			if n > 2 {
				t.Fatalf("%d runs at once with -jobs 2", n)
			}
			release <- struct{}{}
		}
		synctest.Wait()
		if code != exitGreen {
			t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
		}
		slices.Sort(ran)
		if !slices.Equal(ran, []string{"FuzzA", "FuzzB", "FuzzC", "FuzzD", "FuzzE"}) {
			t.Fatalf("ran %v", ran)
		}
		if !strings.HasSuffix(out.String(), "fuzz: 5 targets, 2 at a time, 1m each: all ok\ncount: 5 tests\n") {
			t.Fatalf("stdout %q", out.String())
		}
	})
}

// A failing target fails the run: its own output is kept, no target starts after it, and the
// closing line names it and its package.
// Risk: a run green with a red target, or one that says only "failed".
func TestAFailingTargetIsRedAndNamed(t *testing.T) {
	targets := []Target{{"FuzzA", "m/a"}, {"FuzzB", "m/b"}, {"FuzzC", "m/c"}}
	var ran []string
	run := func(_ context.Context, _ string, tg Target, _ string, _ int) (string, error) {
		ran = append(ran, tg.Name)
		if tg.Name == "FuzzB" {
			return "--- FAIL: FuzzB (0.01s)\nFailing input written to testdata/fuzz/FuzzB/1f2e3d\n", errors.New("go test exited 1")
		}
		return "", nil
	}
	var out, errOut bytes.Buffer
	code := command(context.Background(), testPlan(1), fixed(targets...), run, noLimit, &out, &errOut)
	if code != exitRed || !slices.Equal(ran, []string{"FuzzA", "FuzzB"}) {
		t.Fatalf("code %d, ran %v, stdout %q", code, ran, out.String())
	}
	for _, want := range []string{
		"Failing input written to testdata/fuzz/FuzzB/1f2e3d\nfuzz: FuzzB in m/b FAILED: go test exited 1\n",
		"fuzz: FuzzB failing input 1f2e3d; replay: go test -run '^FuzzB$/^1f2e3d$' m/b\n",
		"fuzz: 1 of 3 targets failed (FuzzB); the first was FuzzB in m/b\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stdout %q lacks %q", out.String(), want)
		}
	}
}

// signalled is a target's limit that ends when fired is closed, with the error the wall clock's
// limit gives, and not before.
type signalled struct {
	context.Context
	fired chan struct{}
}

func (s signalled) Done() <-chan struct{} { return s.fired }

func (s signalled) Err() error {
	select {
	case <-s.fired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// A target that never stops is ended at its limit and fails, named. The limit fires once the
// target is running, so no verdict depends on how fast the host schedules it.
// Risk: one hung target holding the run until a job is killed.
func TestATargetPastItsLimitFails(t *testing.T) {
	fired := make(chan struct{})
	limit := func(c context.Context, _ Target) (context.Context, context.CancelFunc) {
		return signalled{c, fired}, func() {}
	}
	run := func(ctx context.Context, _ string, _ Target, _ string, _ int) (string, error) {
		close(fired)
		<-ctx.Done()
		return "", ctx.Err()
	}
	var out, errOut bytes.Buffer
	code := command(context.Background(), testPlan(1), fixed(Target{"FuzzHang", "m/h"}), run, limit, &out, &errOut)
	if code != exitRed || !strings.Contains(out.String(), "fuzz: FuzzHang in m/h FAILED: did not stop within its time and grace\n") {
		t.Fatalf("code %d, stdout %q", code, out.String())
	}
}

// A module with no target is green and says so.
// Risk: a run that is red, or silent, where there is nothing to fuzz.
func TestNoTargetIsGreenAndSaysSo(t *testing.T) {
	run := func(context.Context, string, Target, string, int) (string, error) {
		return "", errors.New("nothing should run")
	}
	var out, errOut bytes.Buffer
	code := command(context.Background(), testPlan(1), fixed(), run, noLimit, &out, &errOut)
	if code != exitGreen || out.String() != "fuzz: no fuzz target in ./...\ncount: 0 tests\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

// A list that fails, as a package whose tests do not build, is red.
func TestAListThatFailsIsRed(t *testing.T) {
	list := func(context.Context, string, []string) ([]Target, error) {
		return nil, errors.New("go test -list exited 1")
	}
	var out, errOut bytes.Buffer
	if code := command(context.Background(), testPlan(1), list, nil, noLimit, &out, &errOut); code != exitRed {
		t.Fatalf("code %d", code)
	}
}

func TestTheDefaultJobsIsAQuarterOfTheCPUsAtLeastOne(t *testing.T) {
	for cpus, want := range map[int]int{1: 1, 3: 1, 4: 1, 8: 2, 15: 3, 16: 4} {
		if got := defaultJobs(cpus); got != want {
			t.Errorf("defaultJobs(%d) = %d, want %d", cpus, got, want)
		}
	}
}

func TestFuzztimeIsADurationOrACount(t *testing.T) {
	for s, ok := range map[string]bool{"1m": true, "30s": true, "100x": true, "1x": true, "0x": false, "x": false, "-1m": false, "0s": false, "soon": false} {
		if _, got := fuzzSpan(s); got != ok {
			t.Errorf("fuzzSpan(%q) ok = %v, want %v", s, got, ok)
		}
	}
}

// The go command line runs the one target alone, its tests off, for the whole fuzztime.
func TestTheGoCommandLineIsTheTargetAlone(t *testing.T) {
	got := fuzzArgs(Target{"FuzzA", "m/a"}, "1m", 3)
	want := []string{"test", "-run", "^$", "-fuzz", "^FuzzA$", "-fuzztime", "1m", "-parallel", "3", "m/a"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

// go test -list's names are read by the package line after them; a test, a benchmark or an
// example of the same output is not a target.
func TestTheListIsReadByPackage(t *testing.T) {
	out := "FuzzA\nFuzzB\nok  \tm/a\t0.01s\n?   \tm/none\t[no test files]\nFuzzC\nok  \tm/c\t(cached)\n"
	got := parseList([]byte(out))
	want := []Target{{"FuzzA", "m/a"}, {"FuzzB", "m/a"}, {"FuzzC", "m/c"}}
	if !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

// module writes a Go module of files into a fresh folder.
func module(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module example.com/m\n\ngo 1.22\n"
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// target is a test file of package pkg with one Fuzz target, which fails on the input "boom".
func target(pkg, name string) string {
	return "package " + pkg + "\n\nimport \"testing\"\n\nfunc " + name + "(f *testing.F) {\n\tf.Add([]byte(\"a\"))\n\tf.Fuzz(func(t *testing.T, b []byte) {\n\t\tif string(b) == \"boom\" {\n\t\t\tt.Fatal(\"boom\")\n\t\t}\n\t})\n}\n"
}

// tree is every file under dir by its hash, and every folder.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			out[rel] = "dir"
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// realGo skips a row on the real go command under -short: each target builds a fuzz binary, which
// is the cost. The release tier and CI run it.
func realGo(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("a row on the real go command's fuzz builds: the release tier and CI run it")
	}
}

// Two targets in two packages both run, green, and a green run leaves the module's tree as it was:
// hatch writes nothing under testdata/fuzz, and go keeps what it finds in its cache.
// Risk: a target left out of the list, or a run that writes into the caller's tree.
func TestTwoTargetsInTwoPackagesRunAndTheTreeIsUnchanged(t *testing.T) {
	realGo(t)
	dir := module(t, map[string]string{
		"a/a.go":      "package a\n",
		"a/a_test.go": target("a", "FuzzA"),
		"b/b.go":      "package b\n",
		"b/b_test.go": target("b", "FuzzB"),
		// a seed of the caller's own, which a green run keeps as it is
		"a/testdata/fuzz/FuzzA/seed": "go test fuzz v1\n[]byte(\"seed\")\n",
		"c/c.go":                     "package c\n",
	})
	before := tree(t, dir)
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"-C", dir, "-fuzztime", "2000x", "-grace", "10m", "-jobs", "1"}, &out, &errOut)
	if code != exitGreen {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	for _, want := range []string{"fuzz: FuzzA in example.com/m/a ok\n", "fuzz: FuzzB in example.com/m/b ok\n", "count: 2 tests\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stdout %q lacks %q", out.String(), want)
		}
	}
	after := tree(t, dir)
	for p, h := range after {
		if before[p] != h {
			t.Errorf("%s was written by a green run", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("%s was removed by a green run", p)
		}
	}
}

// A failing input planted in a target's corpus is red, and the run names the target, its package,
// the input and the command that replays it.
// Risk: a red target whose input the caller cannot find.
func TestAPlantedFailingInputIsRedAndNamed(t *testing.T) {
	realGo(t)
	dir := module(t, map[string]string{
		"a/a.go":                        "package a\n",
		"a/a_test.go":                   target("a", "FuzzA"),
		"a/testdata/fuzz/FuzzA/planted": "go test fuzz v1\n[]byte(\"boom\")\n",
	})
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"-C", dir, "-fuzztime", "20x", "-grace", "10m", "-jobs", "1"}, &out, &errOut)
	if code != exitRed {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	for _, want := range []string{
		"fuzz: FuzzA in example.com/m/a FAILED: go test exited 1\n",
		"fuzz: FuzzA failing input planted; replay: go test -run '^FuzzA$/^planted$' example.com/m/a\n",
		"the first was FuzzA in example.com/m/a\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stdout %q lacks %q", out.String(), want)
		}
	}
}

// A seed file's name is the repository's: one a shell would read as more than a name gets no
// replay line, only the name, quoted. On the real go command, with a name every system can hold.
// Risk: a line hatch tells a person to paste that runs more than the go command.
func TestAnUnsafeSeedNameGetsNoReplayLine(t *testing.T) {
	realGo(t)
	dir := module(t, map[string]string{
		"a/a.go":                        "package a\n",
		"a/a_test.go":                   target("a", "FuzzA"),
		"a/testdata/fuzz/FuzzA/x';sh;'": "go test fuzz v1\n[]byte(\"boom\")\n",
	})
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"-C", dir, "-fuzztime", "20x", "-grace", "10m", "-jobs", "1"}, &out, &errOut)
	if code != exitRed {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
	want := "fuzz: FuzzA failing input \"x';sh;'\"; no replay line, as its name is not safe for a shell\n"
	if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "replay: ") {
		t.Fatalf("stdout %q, want %q and no replay", out.String(), want)
	}
}

// Only a name of [A-Za-z0-9._#+-] gets a replay line: go's hex names and f.Add's seed#<n> do, and
// a name holding a quote, a shell's separators, a redirect or a control byte does not.
func TestOnlyASafeNameGetsAReplayLine(t *testing.T) {
	tg := Target{"FuzzA", "m/a"}
	for id, safe := range map[string]bool{
		"1f2e3d4c5b6a": true, "seed#0": true, "a.b-c_d+e": true,
		"x';sh<p;'": false, "a b": false, "a`b`": false, "a$b": false, "a&b": false, "a>b": false, "a\x1b[2Jb": false, "a\\b": false,
	} {
		got := replay(tg, id)
		if strings.Contains(got, "replay: go test") != safe {
			t.Errorf("%q: %q", id, got)
		}
		if !safe && !strings.Contains(got, fmt.Sprintf("%q", id)) {
			t.Errorf("%q is not named quoted: %q", id, got)
		}
	}
}

// A module with no target, on the real go command, is green and says so.
func TestAModuleWithNoTargetIsGreen(t *testing.T) {
	realGo(t)
	dir := module(t, map[string]string{"a/a.go": "package a\n", "a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"})
	var out, errOut bytes.Buffer
	code := Run(context.Background(), []string{"-C", dir}, &out, &errOut)
	if code != exitGreen || out.String() != "fuzz: no fuzz target in ./...\ncount: 0 tests\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{{"-jobs", "0"}, {"-grace", "0s"}, {"-fuzztime", "0x"}, {"-nope"}} {
		var out, errOut bytes.Buffer
		if code := Run(context.Background(), args, &out, &errOut); code != exitUsage || !strings.HasPrefix(errOut.String(), "usage: hatch fuzz") {
			t.Errorf("%q: code %d, stderr %q", args, code, errOut.String())
		}
	}
}
