// Package ending is how hatch ends the runs it starts when it is itself ended: the Grace a run it ends
// is given, and the context a command ends on SIGTERM or an interrupt.
//
// go-proc's tree on Unix is a process group, and each run hatch starts leads a group of its own, so a
// run nested in another run (hatch budget runs task, task runs gates, gates runs hatch tests, hatch
// tests runs go test) is out of the outer run's kill. A kill reaches a nested run only when the
// runner between them is given a TERM it can catch and ends its own run before it exits: the Grace
// gives it that TERM, and Context makes it end its run on it.
package ending

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// Grace is how long a run hatch ends has between the TERM and the kill, where this system holds one.
// A few seconds: the TERM reaches each nested runner at once, and a runner that ends its own run on
// it needs no more; the Grace only bounds a program that catches the TERM and does not end.
const Grace = 5 * time.Second

// Graced is c with Grace, where go-proc holds a Grace for it here, and c as given where it does not:
// on Windows, where a run with no terminal is sent no signal it can catch, a run's job holds every
// run nested in it, and its kill reaches them all with no Grace.
func Graced(c proc.Cmd) proc.Cmd {
	g := c
	g.Grace = Grace
	if _, err := proc.Holds(g); errors.Is(err, proc.ErrNotHeld) {
		return c
	}
	return g
}

// caught is the signal Context caught, for Exit to end the process by.
var caught atomic.Value

// Context is ctx ended by the first SIGTERM or interrupt, so each run started on it is ended, its own
// tree with it, before the command returns. That first signal is then given back its default, so a
// second one ends the process at once, as it does a command that sets no handler. stop ends ctx and
// the handler.
func Context(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case s := <-ch:
			signal.Stop(ch)
			caught.Store(s)
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(ch); cancel() }
}

// Exit ends the process with code, or, when Context caught a signal, by that signal, as its default
// would have ended it had no handler been set: a caller that sent it reads the same end it read
// before hatch caught it. Where a process cannot send itself the signal (Windows), code is the end.
func Exit(code int) {
	if s, ok := caught.Load().(os.Signal); ok {
		signal.Reset(s)
		if p, err := os.FindProcess(os.Getpid()); err == nil && p.Signal(s) == nil {
			time.Sleep(time.Second) // the signal is delivered at once; code is the end only if it is not
		}
	}
	os.Exit(code)
}
