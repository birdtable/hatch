package tests

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// --json writes every event of a green run's stream, and changes neither stdout nor the exit code.
func TestJSONFileHoldsTheGreenStream(t *testing.T) {
	module(t, "func TestA(t *testing.T) {}\nfunc TestB(t *testing.T) { t.Skip(\"later\") }\n")
	plainCode, plainOut, plainErr := run("--timeout", "2m", "./...")
	file := filepath.Join(t.TempDir(), "f.json")
	code, out, errs := run("--timeout", "2m", "--json", file, "./...")
	if code != 0 || code != plainCode || out != plainOut || errs != plainErr {
		t.Fatalf("with the flag: code %d, out %q, err %q; without: code %d, out %q, err %q", code, out, errs, plainCode, plainOut, plainErr)
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Test":"TestA"`, `"Test":"TestB"`, `"Action":"skip"`, `"Action":"pass"`} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("stream lacks %s: %q", want, got)
		}
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, `"Action":"pass"`) {
		t.Fatalf("last event is not the final pass: %q", last)
	}
}

// The spelling --json=<file> is the same flag.
func TestJSONFileEqualsSpelling(t *testing.T) {
	module(t, "func TestA(t *testing.T) {}\n")
	file := filepath.Join(t.TempDir(), "f.json")
	if code, out, errs := run("--timeout", "2m", "--json="+file, "./..."); code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errs)
	}
	if got, err := os.ReadFile(file); err != nil || !strings.Contains(string(got), `"Test":"TestA"`) {
		t.Fatalf("file %q, err %v", got, err)
	}
}

// onStarted is a run's stream that calls then once it holds the run event of TestA.
type onStarted struct {
	seen bytes.Buffer
	then func()
}

func (o *onStarted) Write(p []byte) (int, error) {
	o.seen.Write(p)
	for line := range strings.SplitSeq(o.seen.String(), "\n") {
		if strings.Contains(line, `"Action":"run"`) && strings.Contains(line, `"Test":"TestA"`) {
			o.then()
		}
	}
	return len(p), nil
}

// A red run and a run ended before its end both leave the stream printed before the end. The second is
// ended once its test's run event has arrived, not at a time, so a slow build or start cuts nothing early.
// A run ended at --timeout leaves by the same path.
func TestJSONFileOnRedAndOnCut(t *testing.T) { //nolint:paralleltest // it changes the folder and tap
	module(t, "func TestA(t *testing.T) { t.Fatal(\"boom\") }\n")
	file := filepath.Join(t.TempDir(), "red.json")
	if code, _, _ := run("--timeout", "2m", "--json", file, "./..."); code != 1 {
		t.Fatalf("red code %d", code)
	}
	if got, _ := os.ReadFile(file); !strings.Contains(string(got), `"Action":"fail"`) {
		t.Fatalf("red stream %q", got)
	}

	module(t, "func TestA(t *testing.T) { time.Sleep(time.Minute) }\n")
	file = filepath.Join(t.TempDir(), "cut.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old := tap
	tap = func(io.Writer) io.Writer { return &onStarted{then: cancel} }
	t.Cleanup(func() { tap = old })
	var out, errs bytes.Buffer
	// --timeout only guards against a hang: the test itself ends after a minute.
	code := Run(ctx, append(slices.Clone(houseFlags), "--timeout", "10m", "--json", file, "./..."), &out, &errs)
	if code != 1 || ctx.Err() == nil {
		t.Fatalf("code %d, cut %v, out %q, err %q", code, ctx.Err() != nil, out.String(), errs.String())
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("no file after a cut: %v", err)
	}
	for _, want := range []string{`"Action":"run"`, `"Test":"TestA"`} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("the cut stream lacks %s, printed before the end: %q", want, got)
		}
	}
}

// A path in a folder that does not exist is exit 2 naming --json, and nothing is judged green.
func TestJSONFileUnwritableIsRefused(t *testing.T) {
	module(t, "func TestA(t *testing.T) {}\n")
	file := filepath.Join(t.TempDir(), "no-such-folder", "f.json")
	code, out, errs := run("--timeout", "2m", "--json", file, "./...")
	if code != 2 || !strings.Contains(errs, "--json") || strings.Contains(out, "green") {
		t.Fatalf("code %d, out %q, err %q", code, out, errs)
	}
}

func TestJSONNeedsAValue(t *testing.T) {
	for _, args := range [][]string{{"--timeout", "2m", "--json"}, {"--timeout", "2m", "--json="}} {
		if code, _, errs := run(args...); code != 2 || !strings.Contains(errs, "--json") {
			t.Fatalf("%v: code %d, err %q", args, code, errs)
		}
	}
}
