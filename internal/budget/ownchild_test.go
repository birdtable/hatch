package budget

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// TestOwnTreeHelper is the programs that row runs, this test binary started with -test.run: the
// program after the "--" is the one it plays.
func TestOwnTreeHelper(t *testing.T) {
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
	case "starter":
		// A tier that starts a child in a tree of its own, as a test binary does through go-proc, and
		// hangs: nothing in it ends that child when the tier is killed.
		if _, err := proc.Start(proc.Detached{
			Path: os.Args[0],
			Args: []string{"-test.run=^TestOwnTreeHelper$", "--", "child", dir},
			Env:  os.Environ(),
		}); err != nil {
			os.Exit(6)
		}
		time.Sleep(time.Minute)
	case "child":
		// It names its pid, and if it is still alive at heldFor it says so, then exits.
		tmp := filepath.Join(dir, "pid.tmp")
		if os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o644) != nil || os.Rename(tmp, filepath.Join(dir, "pid")) != nil {
			os.Exit(4)
		}
		time.Sleep(heldFor)
		os.WriteFile(filepath.Join(dir, "survived"), []byte("alive at "+heldFor.String()), 0o644)
	}
}

// A hung tier's child in a process group of its own on Unix, or a job of its own on Windows, is gone
// once the hang guard has fired: it is not left running with nothing to end it.
func TestAHungTiersChildInATreeOfItsOwnEndsWithIt(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "any-name.yaml")
	if err := os.WriteFile(p, []byte("own: 0.3\nown-cpu: 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--cpu", "--cpu-row", decimalCPURow, "--budgets", p, "--row", decimalRow, "--tier", "own",
		"--since", strconv.FormatInt(time.Now().Unix(), 10), "--", os.Args[0], "-test.run=^TestOwnTreeHelper$", "--", "starter", dir}
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, time.Now(), fixed(50), &out, &errb)
	if code != exitFailed || !strings.Contains(errb.String(), "hatch budget: own: hung: still running at 3s") {
		t.Fatalf("got %d, out %q, err %q", code, out.String(), errb.String())
	}
	pid, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatalf("the child never started, so the row proves nothing: %v", err)
	}
	// Its parent as hatch budget returns: on Unix a child left alive is ppid 1 here.
	parent := parentOf(string(pid))
	started, err := os.Stat(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	// Wait past the child's own end: a child still alive then has written its file.
	time.Sleep(time.Until(started.ModTime().Add(heldFor + time.Second)))
	if b, err := os.ReadFile(filepath.Join(dir, "survived")); err == nil {
		t.Fatalf("child pid %s outlived hatch budget (%s)%s", pid, b, parent)
	}
}
