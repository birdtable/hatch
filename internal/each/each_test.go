package each

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestMain lets this test binary stand in for the command a row runs: "show" prints five lines naming GOOS and
// GOARCH, "failon <goos>" does the same and exits 1 when GOOS is that, and "hang" waits to be ended.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "show", "failon":
			for i := range 5 {
				fmt.Printf("line %d goos=%s goarch=%s\n", i, os.Getenv("GOOS"), os.Getenv("GOARCH"))
				time.Sleep(time.Millisecond)
			}
			if os.Args[1] == "failon" && os.Getenv("GOOS") == os.Args[2] {
				os.Exit(1)
			}
			os.Exit(0)
		case "hang":
			time.Sleep(20 * time.Second)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func self(t *testing.T) string {
	t.Helper()
	p, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

// Every system green is exit 0, the command's GOOS and GOARCH are the system's own, and each system has its
// line.
//
// What it costs when this fails: a lint or a build runs for the host's system, and a library ships a break on
// another.
func TestEachSystemRunsWithItsOwnGOOSAndGOARCH(t *testing.T) {
	t.Setenv("GOOS", "plan9")
	t.Setenv("GOARCH", "inherited")
	code, out, errb := run(t, "--system", "linux/arm64", "--system", "windows", "--", self(t), "show")
	if code != 0 {
		t.Fatalf("exit %d, want 0\n%s%s", code, out, errb)
	}
	for _, want := range []string{
		"goos=linux goarch=arm64",
		"goos=windows goarch=inherited",
		": linux/arm64: ok\n",
		": windows: ok\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "plan9") {
		t.Errorf("the caller's GOOS reached a run:\n%s", out)
	}
}

// One red system is exit 1 and the others still print their lines and their output.
//
// What it costs when this fails: a failure on one system stops the run, and the rest are never seen, or it
// passes.
func TestOneRedSystemIsRedAndTheOthersStillPrint(t *testing.T) {
	t.Parallel()
	code, out, errb := run(t, "--system", "linux", "--system", "windows", "--system", "darwin", "--", self(t), "failon", "windows")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, out, errb)
	}
	for _, want := range []string{": windows: red, exit 1\n", ": linux: ok\n", ": darwin: ok\n", "goos=linux", "goos=darwin"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errb, "1 of 3 systems red") {
		t.Errorf("stderr %q does not count the red systems", errb)
	}
}

// A run's output is written whole when it ends: no two systems' lines are mixed.
//
// What it costs when this fails: a failure's lines are shuffled with another system's and cannot be read.
func TestEachSystemsOutputIsWrittenWhole(t *testing.T) {
	t.Parallel()
	_, out, _ := run(t, "--system", "linux", "--system", "windows", "--system", "darwin", "--system", "freebsd", "--", self(t), "show")
	var order []string
	for _, l := range strings.Split(out, "\n") {
		_, rest, ok := strings.Cut(l, "goos=")
		if !ok {
			continue
		}
		g, _, _ := strings.Cut(rest, " ")
		if len(order) == 0 || order[len(order)-1] != g {
			order = append(order, g)
		}
	}
	if len(order) != 4 {
		t.Errorf("the lines of the systems came in runs %v, want each system's five lines together:\n%s", order, out)
	}
	// Each system's verdict line follows its own five lines.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := 0; i+5 < len(lines); i += 6 {
		_, rest, _ := strings.Cut(lines[i], "goos=")
		g, _, _ := strings.Cut(rest, " ")
		if want := ": " + g + ": ok"; !strings.HasSuffix(lines[i+5], want) {
			t.Errorf("line %d is %q, want the verdict %q after the five lines of %s", i+5, lines[i+5], want, g)
		}
	}
}

// A command held past --timeout is ended and red, and its system is named.
//
// What it costs when this fails: a hung lint hangs the tier.
func TestACommandPastTheTimeoutIsRedAndNamesItsSystem(t *testing.T) {
	t.Parallel()
	code, out, _ := run(t, "--system", "linux", "--timeout", "300ms", "--", self(t), "hang")
	if code != 1 || !strings.Contains(out, ": linux: red") {
		t.Errorf("exit %d, out %q, want 1 and linux named red", code, out)
	}
}

// No system, a system twice, one in a form it is not, no command, a timeout of zero and a command that is not on
// PATH are exit 2 with the usage or the refusal, and nothing runs.
//
// What it costs when this fails: a mistyped row runs for no system and is green.
func TestAWrongFlagIsAUsageError(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--", self(t), "show"},
		{"--system", "linux", "--system", "linux", "--", self(t), "show"},
		{"--system", "Linux", "--", self(t), "show"},
		{"--system", "linux/amd64/x", "--", self(t), "show"},
		{"--system", "linux"},
		{"--system", "linux", "--timeout", "0s", "--", self(t), "show"},
		{"--system", "linux", "--", "no-such-program-on-path"},
	} {
		code, out, errb := run(t, args...)
		if code != 2 || out != "" || errb == "" {
			t.Errorf("hatch each %q: exit %d, out %q, err %q, want 2 and a message", args, code, out, errb)
		}
	}
}
