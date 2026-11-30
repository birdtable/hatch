// Package each runs one command once for each system the caller names.
//
// Built on: the standard library, and go-proc's proc.Run, which starts each run and ends its tree.
// Adds: GOOS and GOARCH set for each run, the runs all together, each one's output held and written when it
// ends, and one verdict line for each system.
// Configured by: the caller. The systems and the program are the caller's, so hatch holds no list of systems
// and no tool: the program after -- is any command that reads GOOS and GOARCH, golangci-lint or go build.
package each

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/ending"
)

const (
	exitGreen      = 0
	exitRed        = 1
	exitUsage      = 2
	defaultTimeout = 30 * time.Minute
	maxOutput      = 16 << 20
)

const usage = `usage: hatch each --system <goos>[/<goarch>]... [--timeout <duration>] -- <command> [args]

hatch each runs the command once for each system named, all together, with GOOS (and GOARCH, when the system
names one) set in its environment in place of the caller's. A run's output is held and written when it ends, so
two systems' lines are never mixed. Each system then has one line on stdout: "<command>: <system>: ok", or
"<command>: <system>: red" with why.

--system    a system, as linux, linux/arm64 or windows/amd64 (required; repeat it; each once)
--timeout   how long each run may take (default 30m); a run past it is ended, tree and all, and is red

exit codes of hatch each:
  0  every system is green
  1  a system is red: the command exited non-zero, was ended at the timeout, or did not run to its end
  2  a usage error, or a command not found on PATH
`

var systemForm = regexp.MustCompile(`^[a-z0-9]+(/[a-z0-9]+)?$`)

// ValidSystem is whether v is a system as --system takes it: linux, or linux/arm64.
func ValidSystem(v string) bool { return systemForm.MatchString(v) }

type system struct{ goos, goarch string }

func (s system) String() string {
	if s.goarch == "" {
		return s.goos
	}
	return s.goos + "/" + s.goarch
}

// Env is env with GOOS, and GOARCH when the system names one, set to the system's: any other value of either
// the caller exported is dropped.
func Env(env []string, s system) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "GOOS") || (s.goarch != "" && strings.EqualFold(name, "GOARCH")) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "GOOS="+s.goos)
	if s.goarch != "" {
		out = append(out, "GOARCH="+s.goarch)
	}
	return out
}

// Run is hatch each: it runs the command for each system and answers the exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("each", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	timeout := fl.Duration("timeout", defaultTimeout, "")
	var systems []system
	bad := false
	seen := map[string]bool{}
	fl.Func("system", "", func(v string) error {
		if !ValidSystem(v) || seen[v] {
			bad = true
			return nil
		}
		seen[v] = true
		goos, goarch, _ := strings.Cut(v, "/")
		systems = append(systems, system{goos, goarch})
		return nil
	})
	if err := fl.Parse(args); err != nil || bad || len(systems) == 0 || fl.NArg() == 0 || *timeout <= 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	argv := fl.Args()
	path, err := exec.LookPath(argv[0])
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		fmt.Fprintf(stderr, "hatch each: %s not found on PATH\n", argv[0])
		return exitUsage
	}
	name := filepath.Base(argv[0])
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		red int
	)
	for _, s := range systems {
		wg.Go(func() {
			res, err := proc.Run(ctx, ending.Graced(proc.Cmd{
				Path:      path,
				Args:      argv[1:],
				Env:       Env(os.Environ(), s),
				Timeout:   *timeout,
				MaxOutput: maxOutput,
				Drain:     2 * time.Second,
			}))
			mu.Lock()
			defer mu.Unlock()
			_, _ = stdout.Write(res.Stdout)
			_, _ = stderr.Write(res.Stderr)
			switch {
			case err != nil:
				red++
				fmt.Fprintf(stdout, "%s: %s: red, did not run to its end: %v\n", name, s, err)
			case res.Code != 0:
				red++
				fmt.Fprintf(stdout, "%s: %s: red, exit %d\n", name, s, res.Code)
			default:
				fmt.Fprintf(stdout, "%s: %s: ok\n", name, s)
			}
		})
	}
	wg.Wait()
	if red > 0 {
		fmt.Fprintf(stderr, "hatch each: %d of %d systems red\n", red, len(systems))
		return exitRed
	}
	return exitGreen
}
