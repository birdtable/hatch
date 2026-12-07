package main

import (
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/tests"
)

// The usage text carries the exit code of a run with no go on PATH.
func TestUsageWritesTheNoGoExitCode(t *testing.T) {
	want := strconv.Itoa(tests.ExitNoGo) + "  go not found on PATH"
	if !strings.Contains(usage, want) {
		t.Fatalf("usage lacks %q:\n%s", want, usage)
	}
}

func TestATestsRunWithNoGoExitsWithItsOwnCode(t *testing.T) {
	t.Setenv("PATH", "")
	if code := run(context.Background(), []string{"tests", "--timeout", "1m", "--red-when", "failed", "--green-word", "g", "--red-word", "r", "./..."}); code != tests.ExitNoGo {
		t.Fatalf("exit %d, want %d", code, tests.ExitNoGo)
	}
}

// peak is a command of hatch: the usage names it, and with no program it is its own usage and exit 2,
// not an unknown command.
func TestHatchPeakIsWired(t *testing.T) {
	for _, want := range []string{"|peak|", "hatch peak "} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q:\n%s", want, usage)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	saved := os.Stderr
	os.Stderr = w
	code := run(context.Background(), []string{"peak"})
	os.Stderr = saved
	w.Close()
	out, _ := io.ReadAll(r)
	if code != 2 || !strings.Contains(string(out), "usage: hatch peak") {
		t.Fatalf("exit %d, want 2 with the usage of peak:\n%s", code, out)
	}
}

// start is a command of hatch, as peak is: named in the usage, and with no program its own usage and
// exit 2, not an unknown command.
func TestHatchStartIsWired(t *testing.T) {
	for _, want := range []string{"|start|", "hatch start "} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q:\n%s", want, usage)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	saved := os.Stderr
	os.Stderr = w
	code := run(context.Background(), []string{"start"})
	os.Stderr = saved
	w.Close()
	out, _ := io.ReadAll(r)
	if code != 2 || !strings.Contains(string(out), "usage: hatch start") {
		t.Fatalf("exit %d, want 2 with the usage of start:\n%s", code, out)
	}
}

// workflows is a command of hatch: the usage names it, and -h is its own usage and exit 2, not an
// unknown command.
func TestHatchWorkflowsIsWired(t *testing.T) {
	for _, want := range []string{"|workflows>", "hatch workflows "} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q:\n%s", want, usage)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	saved := os.Stderr
	os.Stderr = w
	code := run(context.Background(), []string{"workflows", "-h"})
	os.Stderr = saved
	w.Close()
	out, _ := io.ReadAll(r)
	if code != 2 || !strings.Contains(string(out), "usage: hatch workflows") {
		t.Fatalf("exit %d, want 2 with the usage of workflows:\n%s", code, out)
	}
}
