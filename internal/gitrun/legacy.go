package gitrun

import (
	"context"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
)

// This file is the only code of hatch that starts git itself. It runs the calls
// that go-gitrun v0.3.3 has no verb for, and they move to go-gitrun's verbs
// when it has them, and this file goes:
//
//   - a log of a scope of commits (a range, or every ref) that lists each
//     commit's paths or raw changes, or its patch with no context, as text, under
//     --attr-source, which hatch secrets reads to see what gitleaks will scan;
//   - symbolic-ref, which hatch tag reads for the branch and for a remote's
//     default branch;
//   - worktree prune, which hatch hook runs after a throwaway tree's removal by
//     git failed and its folder is gone. It checks nothing out.

// Run runs git in dir with args and returns its result, whatever its exit
// code. The environment is gitenv.Env over proc.Bare, so no variable of the
// caller's and no configuration of the host's moves it, with replace refs
// off; the arguments are gitenv.ReadArgs, so no hook and no file system
// monitor of the folder's runs. An error is a git that did not start, or a
// run that was ended at its bounds.
func (g Git) Run(ctx context.Context, dir string, args ...string) (proc.Result, error) {
	return proc.Run(ctx, proc.Cmd{
		Path:      g.Path,
		Args:      gitenv.ReadArgs(dir, args...),
		Env:       gitenv.Env(proc.Bare(), "GIT_NO_REPLACE_OBJECTS=1"),
		Timeout:   g.Timeout,
		MaxOutput: g.MaxOutput,
		// Windows refuses a run of no Drain: it bounds each read of the
		// output after the kill, and git leaves nothing behind it.
		Drain: 2 * time.Second,
	})
}

// Stream is Run with git's stdout given to out as it is written, so no byte of it is held and none is capped: the
// patch of a large history is counted while it is read. Stderr is dropped, so Result holds neither stream. A run past Timeout is ended, and is an error, as in Run.
func (g Git) Stream(ctx context.Context, dir string, out io.Writer, args ...string) (proc.Result, error) {
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      g.Path,
		Args:      gitenv.ReadArgs(dir, args...),
		Env:       gitenv.Env(proc.Bare(), "GIT_NO_REPLACE_OBJECTS=1"),
		Timeout:   g.Timeout,
		Stdout:    out,
		Stderr:    io.Discard,
		Stream:    true,
		MaxOutput: math.MaxInt,
		Drain:     2 * time.Second,
	})
	if err != nil {
		return res, fmt.Errorf("git, streamed: %w", err)
	}
	return res, nil
}
