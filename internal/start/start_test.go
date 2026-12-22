package start

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// helperVar makes the test binary act as the program a run starts: "quick" exits at once, "slow"
// after 500ms, "fail" exits 3, "loud" writes more than a run may and stays, "hang" starts a "beat" child and never ends, and "beat" appends to
// the file in beatVar until it is ended.
const (
	helperVar = "START_HELPER"
	beatVar   = "START_BEAT"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperVar); mode != "" {
		helper(mode)
		return
	}
	os.Exit(m.Run())
}

func helper(mode string) {
	switch mode {
	case "slow":
		time.Sleep(500 * time.Millisecond)
	case "fail":
		os.Stderr.WriteString("the helper's own reason\n")
		os.Exit(3)
	case "loud":
		block := make([]byte, 1<<20)
		for range maxOutput/len(block) + 1 {
			_, _ = os.Stdout.Write(block)
		}
		time.Sleep(time.Minute)
	case "hang":
		env := append(os.Environ(), helperVar+"=beat")
		_, _ = proc.Run(context.Background(), proc.Cmd{Path: os.Args[0], Env: env, Timeout: time.Minute, MaxOutput: 1 << 20})
		time.Sleep(time.Minute)
	case "beat":
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			f, err := os.OpenFile(os.Getenv(beatVar), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				os.Exit(4)
			}
			_, _ = f.WriteString(".")
			_ = f.Close()
		}
	}
	os.Exit(0)
}

// started runs hatch start with flags on this binary as the helper in mode.
func started(t *testing.T, mode string, flags ...string) (int, string, string) {
	t.Helper()
	t.Setenv(helperVar, mode)
	var out, errs bytes.Buffer
	code := Run(t.Context(), append(flags, "--", os.Args[0]), &out, &errs)
	return code, out.String(), errs.String()
}

func TestAProgramOverTheLimitIsRed(t *testing.T) {
	code, out, errs := started(t, "slow", "--runs", "2", "--best-max", "100ms")
	if code != 1 || !strings.Contains(out, "run 2 of 2") || !strings.Contains(out, ": over") {
		t.Fatalf("exit %d, want 1, each run and over:\n%s%s", code, out, errs)
	}
}

func TestAProgramUnderTheLimitIsGreen(t *testing.T) {
	code, out, errs := started(t, "quick", "--runs", "3", "--best-max", "30s")
	if code != 0 || !strings.Contains(out, "run 3 of 3") || !strings.Contains(out, "best ") || !strings.Contains(out, ": within") {
		t.Fatalf("exit %d, want 0, each run, the best and within:\n%s%s", code, out, errs)
	}
}

// A run past its --timeout is ended with the process it started, and is red whatever the limit.
func TestAHungRunIsEndedWithItsTreeAndIsRed(t *testing.T) {
	beat := filepath.Join(t.TempDir(), "beat")
	t.Setenv(beatVar, beat)
	code, out, errs := started(t, "hang", "--runs", "1", "--best-max", "30s", "--timeout", "5s")
	if code != 1 || !strings.Contains(out, "ended at the --timeout of 5s") {
		t.Fatalf("exit %d, want 1 and the timeout:\n%s%s", code, out, errs)
	}
	last, err := os.Stat(beat)
	if err != nil {
		t.Fatalf("the child never ran, so its end proves nothing: %v", err)
	}
	// The kill may land after the run returns, so what is asked is that the file stops growing. A child that lives on
	// writes some twenty bytes between two reads.
	for range 10 {
		time.Sleep(time.Second) //nolint:forbidigo // tests.isolation.6: a grandchild gives no signal but its file, so the reads are spaced by beats
		next, err := os.Stat(beat)
		if err != nil {
			t.Fatal(err)
		}
		if next.Size() == last.Size() {
			return
		}
		last = next
	}
	t.Fatalf("the child outlived the run: still writing, %d bytes so far", last.Size())
}

// A program that fails fast is not a fast start.
func TestAFailedRunIsRed(t *testing.T) {
	code, out, errs := started(t, "fail", "--runs", "2", "--best-max", "30s")
	if code != 1 || !strings.Contains(out, "exited 3") || !strings.Contains(errs, "the helper's own reason") {
		t.Fatalf("exit %d, want 1, the code and the program's stderr:\n%s%s", code, out, errs)
	}
}

func TestARunThatWritesTooMuchIsEndedAndRed(t *testing.T) {
	code, out, errs := started(t, "loud", "--runs", "1", "--best-max", "30s", "--timeout", "30s")
	if code != 1 || !strings.Contains(out, ": red") || !strings.Contains(out, "no best") || strings.Contains(out, "--timeout") {
		t.Fatalf("exit %d, want 1 and a run ended for its output, not its time:\n%s%s", code, out, errs)
	}
}

func TestAnInterruptJudgesNothing(t *testing.T) {
	t.Setenv(helperVar, "quick")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out, errs bytes.Buffer
	code := Run(ctx, []string{"--runs", "2", "--best-max", "30s", "--", os.Args[0]}, &out, &errs)
	if code != 2 || !strings.Contains(errs.String(), "interrupted in run 1 of 2: nothing is judged") || out.Len() != 0 {
		t.Fatalf("exit %d, want 2 and the interrupt:\n%s%s", code, out.String(), errs.String())
	}
}

func TestRunsBelowOneAndOtherBadCommandLinesAreRefused(t *testing.T) {
	for want, args := range map[string][]string{
		"--runs must be 1 or more":      {"--runs", "0", "--best-max", "1s", "--", os.Args[0]},
		"--runs must be":                {"--runs", "-1", "--best-max", "1s", "--", os.Args[0]},
		"--best-max must be above zero": {"--runs", "1", "--", os.Args[0]},
		"--timeout must be above zero":  {"--runs", "1", "--best-max", "1s", "--timeout", "0s", "--", os.Args[0]},
		"no -- before the program":      {"--runs", "1", "--best-max", "1s", os.Args[0]},
		"no program after --":           {"--runs", "1", "--best-max", "1s", "--"},
		"unexpected argument":           {"--runs", "1", "--best-max", "1s", "x", "--", os.Args[0]},
		"not found on PATH":             {"--runs", "1", "--best-max", "1s", "--", "no-such-program-here"},
	} {
		t.Setenv(helperVar, "quick")
		var out, errs bytes.Buffer
		if code := Run(t.Context(), args, &out, &errs); code != 2 || !strings.Contains(errs.String(), want) || out.Len() != 0 {
			t.Errorf("Run(%q) = %d, want 2 and %q and no run:\n%s%s", args, code, want, out.String(), errs.String())
		}
	}
}
