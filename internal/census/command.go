package census

// The hatch census command: the census of the standard library for the go on PATH, printed as TSV.
// Package census itself reaches no disk and starts no program; this file is the one that does, and
// it starts go through go-proc.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/ending"
)

// goTimeout bounds each go command: go list -e std for a port reads the whole standard library.
const goTimeout = 10 * time.Minute

// maxOutput caps what one go command may write on a stream, far above go list -e std.
const maxOutput = 1 << 28

// goEnv is the environment every go command of the census runs in, after the caller's: the go on
// PATH, with no workspace and cgo off.
func goEnv() []string { return []string{"GOTOOLCHAIN=local", "GOWORK=off", "CGO_ENABLED=0"} }

// Run is hatch census: args are its arguments, the TSV goes to stdout and every other line to
// stderr. It prints the census of the go on PATH, run in the folder -C names (the current one by
// default), with GOTOOLCHAIN=local, GOWORK=off and CGO_ENABLED=0, so the census is of the go that
// runs and of no toolchain a go.mod there would switch to, and each go list in ListEnv too, so no
// GOFLAGS, go env file or workspace of the caller's reaches it.
//
// stdout is the TSV: a line for each identifier, in name order, of four fields split by tabs, its
// name, its reasons joined by "; ", the doc sentence that matched and the name it reaches. stderr is
// one line, the toolchain and the counts: "go1.27.4: P packages and N identifiers read for 3 ports;
// D differ by system".
//
// The exit code is 0 when the census is printed, 1 when the go tool fails, a file does not parse or
// the census read no port or no identifier, and 2 for arguments it does not take.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("census", flag.ContinueOnError)
	set.SetOutput(stderr)
	dir := set.String("C", ".", "the `folder` the go tool runs in")
	if err := set.Parse(args); err != nil {
		return 2
	}
	if set.NArg() != 0 {
		fmt.Fprintf(stderr, "census: takes no arguments but -C, and was given %q\n", set.Args())
		return 2
	}
	c, version, err := OfDir(ctx, *dir)
	if err != nil {
		return failed(stderr, err)
	}
	if _, err := io.WriteString(stdout, c.TSV()); err != nil {
		return failed(stderr, err)
	}
	if _, err := fmt.Fprintf(stderr, "%s: %d packages and %d identifiers read for %d ports; %d differ by system\n",
		version, c.Packages, c.Read, len(c.Ports), len(c.Differ)); err != nil {
		return 1
	}
	return 0
}

// failed says why the census stopped, and is the exit code for it.
func failed(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "census: %v\n", err)
	return 1
}

// inDir is the go on PATH run in dir, under the caller's environment with goEnv and then the
// census's own variables after it. A failure carries what go wrote to stderr.
func inDir(dir string, last ...string) (Go, error) {
	path, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("go not found on PATH")
	}
	if path, err = filepath.Abs(path); err != nil {
		return nil, err
	}
	return func(ctx context.Context, env []string, args ...string) ([]byte, error) {
		env = slices.Concat(env, last)
		res, err := proc.Run(ctx, ending.Graced(proc.Cmd{
			Path:      path,
			Args:      args,
			Dir:       dir,
			Env:       append(append(os.Environ(), goEnv()...), env...),
			Timeout:   goTimeout,
			MaxOutput: maxOutput,
		}))
		if err != nil {
			return nil, fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
		}
		if res.Code != 0 {
			return nil, fmt.Errorf("go %s: exit status %d\n%s", strings.Join(args, " "), res.Code, strings.TrimSpace(string(res.Stderr)))
		}
		return res.Stdout, nil
	}, nil
}

// OfDir takes the census of the go on PATH run in dir, as Run does, and is the go's version with it.
func OfDir(ctx context.Context, dir string) (*Census, string, error) {
	goTool, err := inDir(dir)
	if err != nil {
		return nil, "", err
	}
	return take(ctx, goTool)
}

// OfToolchain takes the census of the Go release named, such as go1.27.4, which the go on PATH
// fetches where it does not hold it. It runs outside every module, so no go.mod asks for another.
func OfToolchain(ctx context.Context, release string) (*Census, error) {
	goTool, err := inDir(string(filepath.Separator), "GOTOOLCHAIN="+release)
	if err != nil {
		return nil, err
	}
	c, version, err := take(ctx, goTool)
	if err == nil && version != release {
		err = fmt.Errorf("go answered as %s, not as %s", version, release)
	}
	return c, err
}

// take is the census of goTool, with its version.
func take(ctx context.Context, goTool Go) (*Census, string, error) {
	env, err := goTool(ctx, nil, "env", "GOROOT", "GOVERSION")
	if err != nil {
		return nil, "", err
	}
	root, version, ok := strings.Cut(strings.TrimSpace(string(env)), "\n")
	if !ok || strings.TrimSpace(root) == "" || strings.TrimSpace(version) == "" {
		return nil, "", fmt.Errorf("go env GOROOT GOVERSION gave %q, not two lines", env)
	}
	c, err := Take(ctx, goTool, os.DirFS(strings.TrimSpace(root)))
	return c, strings.TrimSpace(version), err
}
