package gitrun

import (
	"context"
	"errors"
	"fmt"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"
)

// AddWorktree makes a work tree of the clone at root at tree, detached at the
// object sha, a full name, by go-gitrun's worktree add, so no hook runs: hooks
// is an empty folder of the caller's, which git is given as its hooks folder.
// go-gitrun refuses before the checkout, and nothing is made, where the clone's
// own configuration (local or worktree scope) defines a clean, smudge or process
// filter, or includes a file (include.path, includeIf): the checkout reads the
// configuration under the new tree's git dir, where an include that holds at no
// read made at root can name a filter. The run takes up to limit, held to
// go-gitrun's 10 seconds to 15 minutes. It fetches nothing, so a partial clone
// that lacks a file of sha's is an error.
func (g Git) AddWorktree(ctx context.Context, root, tree, sha, hooks string, limit time.Duration) error {
	if g.R == nil {
		return errors.New("the Git has no go-gitrun: make it with Open")
	}
	at, err := gg.Path().Value(tree)
	if err != nil {
		return err
	}
	rev, err := gg.OID().Value(sha)
	if err != nil {
		return err
	}
	none, err := gg.Path().Value(hooks)
	if err != nil {
		return err
	}
	v := gg.Verb{
		Name:     "worktree-add",
		Args:     Args(Word("worktree", "add", "--quiet", "--detach", "--"), []gg.Arg{gg.Slot(gg.Path()), gg.Slot(gg.OID())}),
		Max:      4096,
		Writes:   true,
		Deadline: checkoutDeadline(limit),
	}
	_, err = g.R.Run(ctx, root, v, gg.Input{Hooks: none}, at, rev)
	if nr, ok := errors.AsType[*gg.NotReady](err); ok {
		return fmt.Errorf("git worktree add: %w (%s)", err, nr.Fix())
	}
	if err != nil {
		return fmt.Errorf("git worktree add: %w", err)
	}
	return nil
}

// checkoutDeadline is limit held to what a checkout may take: at least the 10
// seconds a read has, and at most go-gitrun's 15 minutes.
func checkoutDeadline(limit time.Duration) time.Duration {
	return min(max(limit, maxDeadline), gg.MaxDeadline)
}
