package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/leak"
	"github.com/birdtable/hatch/internal/shim"
)

// namesVar is the variable the built-in push check reads the private-names list from.
const namesVar = "GRAGAS_NAMES_FILE"

// builtinKeep are the variables the built-in push check keeps beside the allowlist: the names list, the two
// switches a person sets to push a change under hooks/ or to the root rules file, the size cap of the secrets
// step (0 reads every file), and the mounts hatch secrets' name checks trust.
func builtinKeep() []string {
	return []string{namesVar, leak.AllowHooksVar, leak.AllowRulesVar, leak.CapVar, "HATCH_MOUNTS"}
}

// builtin is the push check hatch hook pre-push runs when its line gives no task: what it runs, and in how long.
// A change to it reaches a library by a move of its pin.
type builtin struct {
	program func() (string, error)        // the running hatch
	warm    []string                      // run first and outside the budget: it builds what a check would else build cold
	checks  [][]string                    // runs of hatch, in order on each pushed tree, the first red ending the push
	gofmt   []string                      // run after checks, its program looked for on PATH: it lists what gofmt would change
	budget  time.Duration                 // the time the checks of one push may take together
	since   func(time.Time) time.Duration // time.Since, which a test swaps
}

// The codes of a red gofmt step: a file listed or not parsed, and no gofmt to run.
const (
	exitUnformatted = 1
	exitNoGofmt     = 3
)

// selfCheck is pushCheck, which a test swaps for a shorter budget.
var selfCheck = pushCheck

func pushCheck() builtin {
	return builtin{
		program: os.Executable,
		warm:    []string{"leak", "--warm"},
		checks:  [][]string{{"leak", "--names-list-env", namesVar}},
		gofmt:   []string{"gofmt", "-l", "."},
		budget:  time.Minute, // room for a busy computer: what ends at it hangs
		since:   time.Since,
	}
}

// shimCall is the call of hatch's shim's pre-push line. The pin's two files are held, so the hatch that runs is
// the one the pushed commit pins.
func shimCall() call {
	return call{
		name:    "pre-push",
		builtin: true,
		sources: []string{shim.PinPath, shim.SumPath},
		keep:    builtinKeep(),
		timeout: defaultTimeout,
	}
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
	type step struct {
		name string
		run  func(context.Context) int
	}
	steps := make([]step, 0, len(h.b.checks)+1)
	for _, args := range h.b.checks {
		steps = append(steps, step{"hatch " + args[0], func(ctx context.Context) int { return h.run(ctx, dir, h.program, args, env) }})
	}
	steps = append(steps, step{"gofmt", func(ctx context.Context) int { return h.gofmt(ctx, dir, env) }})
	for _, s := range steps {
		bounded, cancel := context.WithTimeout(ctx, h.left)
		start := time.Now()
		h.cut = false
		code := s.run(bounded)
		cancel()
		h.left -= h.b.since(start)
		if h.left <= 0 {
			return refuse("%s", h.overrun(s.name, code))
		}
		if code != exitDone {
			return code
		}
	}
	return exitDone
}

// overrun is what a push past its budget is told. Only a check the budget cut off is said to have found
// nothing: one that ended by itself answered.
func (h *hook) overrun(name string, code int) string {
	past := fmt.Sprintf("the push check ran past its %s at %s", h.b.budget, name)
	switch {
	case h.cut:
		return past + ": time ran out, which is not a finding, so what it had left to check is unchecked. Push again when this computer has less to do"
	case code != exitDone:
		return fmt.Sprintf("%s, which had ended with %d: what it said is above, and what came after it is unchecked", past, code)
	}
	return past + ": time ran out, so what came after it is unchecked. Push again when this computer has less to do"
}

// gofmt runs h.b.gofmt at dir with env. It is green only when gofmt is on env's PATH, ends with 0 and lists no
// file; each file it lists is a line on stdout.
func (h *hook) gofmt(ctx context.Context, dir string, env []string) int {
	say := func(format string, a ...any) {
		fmt.Fprintf(h.stderr, "hatch hook pre-push: "+format+"\n", a...) //nolint:errcheck // the code answers, the line only says why
	}
	path, err := find(dir, h.b.gofmt[0], env)
	if err != nil {
		say("refused: gofmt not found on PATH")
		return exitNoGofmt
	}
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      path,
		Args:      h.b.gofmt[1:],
		Dir:       dir,
		Env:       env,
		Timeout:   h.c.timeout,
		MaxOutput: maxOutput,
		Drain:     proc.DefaultDrain,
	})
	h.cut = errors.Is(err, context.DeadlineExceeded)
	code, why := taskEnd(res, err)
	if why != "" {
		say("gofmt %s", why)
		return code
	}
	list := strings.TrimSpace(string(res.Stdout))
	if list != "" {
		fmt.Fprintln(h.stdout, list) //nolint:errcheck // the list is for the person; the code refuses the push
	}
	if code != exitDone {
		say("refused: gofmt exited %d: %s", code, strings.TrimSpace(string(res.Stderr)))
		return exitUnformatted
	}
	if list != "" {
		say("refused: gofmt would change %d files", strings.Count(list, "\n")+1)
		return exitUnformatted
	}
	return exitDone
}
