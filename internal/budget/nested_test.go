package budget

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/ending"
)

// heldFor is how long the grandchild of TestAHungTiersNestedRunEndsWithIt lives if nothing ends it,
// past the hang guard's 3 s and long enough for the guard's kill to come first on a slow runner.
const heldFor = 6 * time.Second

// TestNestedRunHelper is the programs that row runs, this test binary started with -test.run: the
// program after the "--" is the one it plays.
func TestNestedRunHelper(t *testing.T) {
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) < 2 {
		return
	}
	dir := args[1]
	switch args[0] {
	case "runner":
		// A runner as gates is one: it ends on a TERM, and starts the next program as a run of its own,
		// whose tree is a group outside the runner's.
		ctx, stop := ending.Context(context.Background())
		defer stop()
		_, err := proc.Run(ctx, ending.Graced(proc.Cmd{
			Path:      os.Args[0],
			Args:      []string{"-test.run=^TestNestedRunHelper$", "--", "held", dir},
			Env:       os.Environ(),
			Timeout:   time.Minute,
			Drain:     2 * time.Second,
			MaxOutput: 1 << 20,
		}))
		if err != nil {
			os.Exit(6)
		}
	case "held":
		// The grandchild: it names its pid, and if it is still alive at heldFor it says so, then exits.
		tmp := filepath.Join(dir, "pid.tmp")
		if os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o644) != nil || os.Rename(tmp, filepath.Join(dir, "pid")) != nil {
			os.Exit(4)
		}
		time.Sleep(heldFor)
		os.WriteFile(filepath.Join(dir, "survived"), []byte("alive at "+heldFor.String()), 0o644)
	}
}

// A tier whose member starts a nested run, as gates does, is hung: the hang guard ends the member, and
// the member's nested run ends with it. The grandchild that run leads is in a group of its own on Unix,
// and must not be left alive with ppid 1 once hatch budget returns: go-proc's kill reaches it, and the
// runner, given a TERM, ends it too.
func TestAHungTiersNestedRunEndsWithIt(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "any-name.yaml")
	if err := os.WriteFile(p, []byte("nested: 0.3\nnested-cpu: 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	args := []string{"--cpu", "--cpu-row", decimalCPURow, "--budgets", p, "--row", decimalRow, "--tier", "nested",
		"--since", strconv.FormatInt(now.Unix(), 10), "--", os.Args[0], "-test.run=^TestNestedRunHelper$", "--", "runner", dir}
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, now, fixed(50), &out, &errb)
	if code != exitFailed || !strings.Contains(errb.String(), "hatch budget: nested: hung: still running at 3s") {
		t.Fatalf("got %d, out %q, err %q", code, out.String(), errb.String())
	}
	pid, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatalf("the grandchild never started, so the row proves nothing: %v", err)
	}
	// Its parent as hatch budget returns: on Unix a grandchild left alive is ppid 1 here.
	parent := parentOf(string(pid))
	started, err := os.Stat(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	// Wait past the grandchild's own end: a grandchild still alive then has written its file.
	time.Sleep(time.Until(started.ModTime().Add(heldFor + time.Second)))
	if b, err := os.ReadFile(filepath.Join(dir, "survived")); err == nil {
		t.Fatalf("grandchild pid %s outlived hatch budget (%s)%s", pid, b, parent)
	}
}

// parentOf is the parent ps names for pid, for the message of a red row: empty where ps is not found or pid is gone.
func parentOf(pid string) string {
	ps, err := exec.LookPath("ps")
	if err != nil {
		return ""
	}
	var b strings.Builder
	if _, err := proc.Run(context.Background(), proc.Cmd{Path: ps, Args: []string{"-o", "ppid=", "-p", pid}, Timeout: 10 * time.Second, Drain: time.Second, MaxOutput: 1 << 16, Stdout: &b}); err != nil {
		return ""
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		return ", its parent pid " + s + " as hatch budget returned"
	}
	return ""
}
