package budget

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/ending"
)

// maxOutput caps what a tier prints through hatch, as the gates do.
const maxOutput = 1 << 28

// ErrTreeNotRead is a tier whose CPU time cannot be said to be the whole tree's: it never passes. Its
// words follow it, and name what was not read.
var ErrTreeNotRead = errors.New("tree not read")

func notRead(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrTreeNotRead, fmt.Sprintf(format, a...))
}

// meter reads the CPU time, user and system, that the processes this one starts from now on have
// used. It is go-proc's reading of each system's tree: getrusage's sum of the children this process
// has waited for on Unix, where a grandchild counts when its own parent waited for it, and the job
// object this process joins on Windows, which holds every descendant. A system or a case where the
// tree cannot be read is an ErrTreeNotRead, by name.
type meter func() (time.Duration, error)

// newMeterFor is newMeter; a row replaces it to make the reading fail.
var newMeterFor = newMeter

// newMeter takes the reading's base and returns the meter that gives the CPU used since.
func newMeter() (meter, error) {
	base, err := proc.ChildrenCPU()
	if err == nil {
		return func() (time.Duration, error) {
			now, err := proc.ChildrenCPU()
			if err != nil {
				return 0, notRead("the children's CPU time cannot be read: %v", err)
			}
			return now - base, nil
		}, nil
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		return nil, notRead("the children's CPU time cannot be read: %v", err)
	}
	// No sum of the waited-for children (Windows): the job object is the tree.
	id, err := proc.JoinTree()
	if err != nil {
		return nil, notRead("no job object to hold the tier: %v", err)
	}
	start, err := proc.Usage(id)
	if err != nil {
		return nil, notRead("the job object's CPU time cannot be read: %v", err)
	}
	return func() (time.Duration, error) {
		u, err := proc.Usage(id)
		if err != nil {
			return 0, notRead("the job object's CPU time cannot be read: %v", err)
		}
		return u.CPU - start.CPU, nil
	}, nil
}

// measure runs the command in a tree of its own and says how much CPU time its tree used, user plus
// system. A descendant still alive when the command's own process has ended is a tree not fully
// reaped, so the sum is short of what the tier used: it is an ErrTreeNotRead and never a reading. The
// command's exit code is returned beside it. The command is killed at timeout, the caller's hang guard:
// go-proc's kill ends its whole tree, what it started in a group, session or job of its own included
// (its bounds are proc.EndTree's), and hung and then stillAlive end the error that says so.
func measure(ctx context.Context, id string, argv []string, timeout time.Duration, hung string, stdout, stderr io.Writer) (code int, used time.Duration, err error) {
	read, err := newMeterFor()
	if err != nil {
		return 0, 0, err
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return 0, 0, fmt.Errorf("%s not found on PATH", argv[0])
	}
	if path, err = filepath.Abs(path); err != nil {
		return 0, 0, err
	}
	// The hang guard is the clock's, not go-proc's Timeout: the command may say it is waiting (clockVar), and the
	// time it waits is not the tier's.
	clk, err := newClock(timeout, time.Now())
	if err != nil {
		return 0, 0, err
	}
	defer clk.remove()
	runCtx, cancel := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		clk.watch(runCtx, cancel)
	}()
	res, err := proc.Run(runCtx, ending.Graced(proc.Cmd{
		Path:      path,
		Args:      argv[1:],
		Env:       append(os.Environ(), clockVar+"="+clk.path), // the tier is the caller's own command: proc's bare environment has no GOCACHE or LocalAppData on Windows
		Timeout:   tierCeiling,
		MaxOutput: maxOutput,
		Drain:     2 * time.Second,
		Stdout:    stdout,
		Stderr:    stderr,
	}))
	cancel(nil)
	<-watched
	waits := clk.finish(time.Now())
	reportWaits(stdout, id, waits)
	if errors.Is(context.Cause(runCtx), errHung) {
		return 0, 0, fmt.Errorf("hung: still running at %v, %s%s%s", timeout, hung, waitedWords(waits), stillAlive(res))
	}
	if err != nil {
		return 0, 0, err
	}
	if res.Left {
		return res.Code, 0, notRead("a descendant outlived the tier%s", heldWords(res.Held))
	}
	used, err = read()
	return res.Code, used, err
}

// stillAlive ends the hung line where go-proc says the tree held a process past its kill, naming
// what Result.Held names, and is empty where it says none.
func stillAlive(res proc.Result) string {
	if !res.Left {
		return ""
	}
	return "; a descendant outlived the kill" + heldWords(res.Held)
}

// heldWords names what go-proc says the tree still held when it found a descendant outlived the tier,
// one entry for each process, "; "-joined after a colon: its pid, its image (quoted) and its parent
// where they were read, and why it counts. A read that failed names no process. Only Windows fills Result.Held,
// so on Linux and macOS it is nil and the words are empty; on Windows it may be empty too, and then
// the words say go-proc named none. Each entry was read at its own instant, so a process named may
// have ended by the time it is printed.
func heldWords(held []proc.HeldProcess) string {
	if held == nil {
		return ""
	}
	if len(held) == 0 {
		return ": go-proc named no process"
	}
	words := make([]string, 0, len(held))
	for _, h := range held {
		if h.Why == proc.HeldUnread {
			words = append(words, "a read of the tree failed (unread)")
			continue
		}
		w := "pid " + strconv.Itoa(h.Pid)
		if h.Image != "" {
			// The image is text the tier's own tree chose, and a file name may hold a newline or
			// U+202E: quoted, as go-proc's HeldProcess.String writes it, it cannot write a line that
			// reads as hatch's own or turn hatch's words around.
			w += " " + strconv.Quote(h.Image)
		}
		if h.Parent != 0 {
			w += ", parent " + strconv.Itoa(h.Parent)
		}
		words = append(words, w+" ("+string(h.Why)+")")
	}
	return ": " + strings.Join(words, "; ")
}
