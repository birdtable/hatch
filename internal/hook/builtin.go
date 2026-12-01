package hook

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdtable/hatch/internal/shim"
)

// namesVar is the variable the built-in push check reads the private-names list from.
const namesVar = "GRAGAS_NAMES_FILE"

// builtinKeep are the variables the built-in push check keeps beside the allowlist: the names list, the switch a
// person sets to push a change under hooks/, and the mounts hatch secrets' name checks trust.
func builtinKeep() []string { return []string{namesVar, "HATCH_ALLOW_HOOKS", "HATCH_MOUNTS"} }

// builtin is the push check hatch hook pre-push runs when its line gives no task: what it runs, and in how long.
// A change to it reaches a library by a move of its pin.
type builtin struct {
	program func() (string, error) // the running hatch
	warm    []string               // run first and outside the budget: it builds what a check would else build cold
	checks  [][]string             // run in order on each pushed tree, the first red ending the push
	budget  time.Duration          // the time the checks of one push may take together
}

// selfCheck is pushCheck, which a test swaps for a shorter budget.
var selfCheck = pushCheck

func pushCheck() builtin {
	return builtin{
		program: os.Executable,
		warm:    []string{"leak", "--warm"},
		checks:  [][]string{{"leak", "--names-list-env", namesVar}, {"fmt", "--dir", "."}},
		budget:  10 * time.Second,
	}
}

// shimmed is the call a pre-push line with no flag and no -- makes, as hatch's shim writes it, with git's remote
// and url as its arguments, or false for any other line. The pin's two files are held, so the hatch that runs is
// the one the pushed commit pins.
func shimmed(args []string) (call, bool) {
	if len(args) == 0 || len(args) > 3 || args[0] != "pre-push" {
		return call{}, false
	}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") {
			return call{}, false
		}
	}
	return call{
		name:      args[0],
		builtin:   true,
		sources:   []string{shim.PinPath, shim.SumPath},
		keep:      builtinKeep(),
		timeout:   defaultTimeout,
		remoteArg: args[1:],
	}, true
}

// check runs the built-in push check on the tree at dir, with env: the pin there must be a release, then each
// check runs as a run of this hatch, bounded together by what is left of the budget. A push that runs past the
// budget is refused, whatever the check answered.
func (h *hook) check(ctx context.Context, dir string, env []string) int {
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(h.stderr, "hatch hook pre-push: refused: "+format+"\n", a...)
		return exitRefused
	}
	mod, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(shim.PinPath)))
	if err != nil {
		return refuse("the pin cannot be read: %v", err)
	}
	version, err := shim.CheckPin(mod)
	if err != nil {
		return refuse("%v", err)
	}
	fmt.Fprintf(h.stdout, "hatch hook pre-push: running the push check of hatch %s, %s in all (git push --no-verify skips it)\n", version, h.b.budget)
	// A warm-up that fails says so itself, and the check that needs what it builds then fails closed.
	if len(h.b.warm) > 0 {
		var said strings.Builder
		warm := *h
		warm.stdout, warm.stderr = io.Discard, &said
		if code := warm.run(ctx, dir, h.program, h.b.warm, env); code != exitDone {
			fmt.Fprintf(h.stderr, "hatch hook pre-push: the warm-up exited %d: %s\n", code, strings.TrimSpace(said.String()))
		}
	}
	for _, args := range h.b.checks {
		bounded, cancel := context.WithTimeout(ctx, h.left)
		start := time.Now()
		code := h.run(bounded, dir, h.program, args, env)
		cancel()
		h.left -= time.Since(start)
		if h.left <= 0 {
			return refuse("the push check ran past its %s at hatch %s, so what it had left to check is unchecked", h.b.budget, args[0])
		}
		if code != exitDone {
			return code
		}
	}
	return exitDone
}
