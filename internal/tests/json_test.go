package tests

import (
	"os"
	"path/filepath"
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

// A red run and a run killed at --timeout both leave the stream printed before the end.
func TestJSONFileOnRedAndOnTimeout(t *testing.T) {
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
	// The build cache is warmed first, so the deadline ends a test that has started, not its build.
	if code, out, errs := run("--timeout", "2m", "-run", "^$", "./..."); code != 1 {
		t.Fatalf("warming run: code %d, out %q, err %q", code, out, errs)
	}
	code, out, _ := run("--timeout", "20s", "--json", file, "-timeout", "5m", "./...")
	if code != 1 || !strings.Contains(out, "red, timed out after 20s") {
		t.Fatalf("code %d, out %q", code, out)
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("no file after a timeout: %v", err)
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
