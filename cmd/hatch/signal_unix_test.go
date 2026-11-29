//go:build unix

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// killAfter is the Grace of the TERM row's run: a hatch that the TERM does not end is killed then.
const killAfter = 10 * time.Second

// TestHatchHelper is hatch itself, this test binary started with -test.run: it writes its pid to the
// file the first argument after "--" names, then runs main's own path with the rest.
func TestHatchHelper(t *testing.T) {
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
	tmp := args[0] + ".tmp"
	if os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o644) != nil || os.Rename(tmp, args[0]) != nil {
		os.Exit(4)
	}
	hatch(args[1:])
}

// startHashing runs hatch names hash with a stdin that stays open and is never written, so it blocks
// reading it, and gives the run's pid once hatch has started, then its result.
func startHashing(t *testing.T, ctx context.Context, grace time.Duration) (int, <-chan proc.Result) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	stdin, w := io.Pipe()
	t.Cleanup(func() { w.Close() })
	done := make(chan proc.Result, 1)
	go func() {
		res, _ := proc.Run(ctx, proc.Cmd{
			Path:      os.Args[0],
			Args:      []string{"-test.run=^TestHatchHelper$", "--", pidFile, "names", "hash"},
			Env:       os.Environ(),
			Stdin:     stdin,
			Timeout:   time.Minute,
			Grace:     grace,
			Drain:     time.Second,
			MaxOutput: 1 << 20,
		})
		done <- res
	}()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatal(err)
			}
			// Let hatch reach its read of stdin.
			time.Sleep(500 * time.Millisecond)
			return pid, done
		}
		if time.Now().After(deadline) {
			t.Fatal("hatch never started")
		}
	}
}

// An interrupt ends a hatch command that is blocked reading stdin, by the interrupt, as it did before
// hatch caught it: a person's Ctrl-C at hatch names hash ends it.
func TestAnInterruptEndsAHatchBlockedOnStdin(t *testing.T) {
	pid, done := startHashing(t, context.Background(), 0)
	p, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		// Code is -1 for an end by a signal, and hatch's own exit code otherwise.
		if res.Code != -1 {
			t.Fatalf("hatch exited %d, want ended by the interrupt; stderr %q", res.Code, res.Stderr)
		}
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("hatch was still running 5 s after the interrupt")
	}
}

// A TERM ends a hatch command that is blocked reading stdin, well before the kill a runner sends at its
// Grace's end: go-proc's ctx end sends the TERM.
func TestATermEndsAHatchBlockedOnStdin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, done := startHashing(t, ctx, killAfter)
	sent := time.Now()
	cancel()
	res := <-done
	if took := time.Since(sent); took > killAfter/2 {
		t.Fatalf("hatch ended %v after the TERM, so by the kill at %v and not the TERM; stderr %q", took.Round(time.Millisecond), killAfter, res.Stderr)
	}
}
