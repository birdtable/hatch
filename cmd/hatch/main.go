// Command hatch is one pinned command for the checks that projects share.
//
// Built on: internal/budget and internal/tests, and through them the standard
// library and go-proc.
// Adds: the commands, budget, tests, names, runs, census, apigate, secrets, age, tag, writes, tools, release, hook, fuzz, lap, charter, leak, size, fmt, each, peak, start, oscode and layers plants, and their exit codes.
// Configured by: the calling project, through the flags of each command, and
// for hatch names the trusted mounts in HATCH_MOUNTS.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/birdtable/hatch/internal/age"
	"github.com/birdtable/hatch/internal/apigate"
	"github.com/birdtable/hatch/internal/budget"
	"github.com/birdtable/hatch/internal/census"
	"github.com/birdtable/hatch/internal/charter"
	"github.com/birdtable/hatch/internal/each"
	"github.com/birdtable/hatch/internal/ending"
	"github.com/birdtable/hatch/internal/format"
	"github.com/birdtable/hatch/internal/fuzz"
	"github.com/birdtable/hatch/internal/hook"
	"github.com/birdtable/hatch/internal/lap"
	"github.com/birdtable/hatch/internal/leak"
	"github.com/birdtable/hatch/internal/names"
	"github.com/birdtable/hatch/internal/oscode"
	"github.com/birdtable/hatch/internal/oscode/words"
	"github.com/birdtable/hatch/internal/peak"
	"github.com/birdtable/hatch/internal/plants"
	"github.com/birdtable/hatch/internal/release"
	"github.com/birdtable/hatch/internal/runs"
	"github.com/birdtable/hatch/internal/secrets"
	"github.com/birdtable/hatch/internal/size"
	"github.com/birdtable/hatch/internal/start"
	"github.com/birdtable/hatch/internal/tag"
	"github.com/birdtable/hatch/internal/tests"
	"github.com/birdtable/hatch/internal/tools"
	"github.com/birdtable/hatch/internal/writes"
)

// usage names the exit codes: the budget command's own are in its usage.
const usage = `usage: hatch <budget|tests|names|runs|census|apigate|secrets|age|tag|writes|tools|release|hook|fuzz|lap|charter|leak|size|fmt|each|peak|start|oscode|layers> [args]

hatch names checks a hashed list of forbidden names against a project: run it with no flag for its usage.
hatch runs checks which package starts which external program against a rules file: run it with no flag for its usage.
hatch census prints the census of the standard library for the go on PATH, every identifier that differs by system, as TSV: run it with -h for its usage.
hatch apigate is the API gate for one module, from one host for the three systems: the systems alike, the breaks since the last tag, and the marks, against the files in api/: run it with -h for its usage.
hatch secrets runs the caller's gitleaks over the history and is green only when it scanned a commit and found nothing: a wrong flag prints its usage.
hatch age refuses a Go module version younger than the caller's window, read from go list: run it with no flag for its usage.
hatch tag holds a tree to what a release built from it must be, at three moments (before the tag, --snapshot, --tagged): run it with no flag for its usage.

hatch writes runs a command and is green only when it wrote nothing under a root, listing the tree before and after: run it with no flag for its usage.
hatch tools fetches, or checks with no network, the release programs a pins file holds by sha256: run it with no flag for its usage.
hatch release check holds a release folder to its checksum file both ways, and each archive to entries every system unpacks the same way, safely: run it with no flag for its usage.

hatch hook runs a git hook's task with an allowlisted environment, at a push only on the clean checkout of what is pushed; with no task it runs the built-in push check, and hatch hook shim prints the hook that calls it: run it with no argument for its usage.
hatch fuzz finds every Fuzz target with go test -list and runs each for a bounded time, a few at once: run it with -h for its usage.
hatch lap times each member of a tier and lists them slowest first, and never fails a tier: run it with no argument for its usage.
hatch leak is what a push runs in place of the tests: it guards what leaves (hooks, public text, names, secrets) and neither builds nor tests: run it with no flag for its usage.

hatch charter holds a library's charter line, the tagline of its README, to its public packages: run it with -h for its usage.
hatch size counts a module's non-test Go lines and holds them to a ceiling: run it with no flag for its usage.
hatch fmt holds a module's Go files to gofmt: run it with -h for its usage.
hatch layers plants proves a module's layer rows are red, by planted packages and the issues the linter gives them: run it with no flag for its usage.
hatch each runs one command once for each system you name, all together, with GOOS and GOARCH set: run it with no flag for its usage.
hatch peak runs a program, or samples a running process by --pid, and reports the memory peak of the set against a limit: run it with no flag for its usage.
hatch start runs a built program a number of times and holds its best start to a limit: run it with no flag for its usage.
hatch oscode finds code that knows one operating system, which would only go red on another: run it with -h for its halves.

hatch tests packages [exclude...] prints go list ./... without the paths named; exit 1 when none is left.

exit codes of hatch tests:
  0  green
  1  red, by the rule --red-when names: a test failed, none ran, or every test skipped
  2  a usage or run error
  3  go not found on PATH
`

func main() {
	hatch(os.Args[1:])
}

// hatch runs the command args name and ends the process: with its exit code, or by the TERM or
// interrupt that ended it.
func hatch(args []string) {
	ctx, stop := ending.Context(context.Background())
	code := run(ctx, args)
	stop()
	ending.Exit(code)
}

// run runs one command on ctx, which main ends on SIGTERM or an interrupt, so each run a command
// started ends its own tree before hatch exits: a runner above hatch that ends it reaches the runs
// hatch nested in it.
func run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "budget":
		return budget.Run(ctx, args[1:], time.Now(), budget.HostLoad, os.Stdout, os.Stderr)
	case "tests":
		return tests.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "secrets":
		return secrets.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "runs":
		return runs.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "census":
		return census.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "apigate":
		return apigate.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "writes":
		return writes.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "tag":
		return tag.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "age":
		return age.Run(ctx, args[1:], time.Now(), os.Stdout, os.Stderr)
	case "tools":
		return tools.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "release":
		return release.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "hook":
		return hook.Run(ctx, ".", os.Environ(), args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "lap":
		return lap.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "leak":
		return leak.Run(ctx, ".", os.Environ(), args[1:], os.Stdout, os.Stderr)
	case "size":
		return size.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "fmt":
		return format.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "layers":
		if len(args) > 1 && args[1] == "plants" {
			return plants.Run(ctx, args[2:], os.Stdout, os.Stderr)
		}
		fmt.Fprint(os.Stderr, "usage: hatch layers plants [flags]: run it with no flag for its usage\n")
		return 2
	case "each":
		return each.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "peak":
		return peak.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "start":
		return start.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "oscode":
		return oscode.Run(ctx, args[1:], os.Stdout, os.Stderr, words.Half(), oscodeCalls(os.Environ()))
	case "charter":
		return charter.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "fuzz":
		return fuzz.Run(ctx, args[1:], os.Stdout, os.Stderr)
	case "names":
		// The trusted mounts are read here, from hatch's own variable, so a
		// wrong one refuses a scan before any file is read. hatch names hash
		// reads no file, and no mount.
		if len(args) > 1 && args[1] == "hash" {
			return names.Run(ctx, args[1:], os.Stdin, os.Stdout, os.Stderr)
		}
		mounts, err := names.Mounts(os.Getenv(names.MountsVar))
		if err != nil {
			fmt.Fprintf(os.Stderr, "hatch names: %v\n", err)
			return 2
		}
		return names.Run(ctx, args[1:], os.Stdin, os.Stdout, os.Stderr, mounts...)
	default:
		fmt.Fprintf(os.Stderr, "hatch: unknown command %q\n", args[0])
		return 2
	}
}
