package hook

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// exitNotArmed is armed's answer for a clone git runs no committed hook in.
const exitNotArmed = 1

// hookNames are the hooks arm and armed hold a clone to.
var hookNames = []string{"pre-commit", "pre-push"}

// armUsage is arm's and armed's part of the usage, after the hooks'.
const armUsage = `arm sets core.hooksPath to the hooks folder, in the clone's own config, so
the clone and its worktrees run its committed hooks. armed proves it: the
value is exactly that folder, and pre-commit and pre-push are each a file of
the work tree, not a link, committed as programs (mode 100755). Both run
from the top of the work tree and refuse:

- a GIT_DIR, GIT_WORK_TREE, GIT_COMMON_DIR or GIT_CONFIG* variable, any
  of which could point git at another repository or another config
- a folder that is not the top of its work tree
- a hook that is a link, a junction or not a regular file

arm never replaces a core.hooksPath another value holds: a person looks at
it first. --hooks is the folder from the top of the tree: relative, clean,
with / and no .. (default hooks).

Exit codes for arm and armed:
  0  armed
  1  armed only: the clone is not armed, and why
  2  a usage error; a refusal
  3  git not found on PATH
`

// redirects are the variables that could point git at another repository or
// another config: arm and armed refuse to run beside them, matched in any
// case, GIT_CONFIG* by its prefix.
var redirects = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"}

// redirected is the first variable of environ that redirects git, or "".
func redirected(environ []string) string {
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == "" {
			continue
		}
		up := strings.ToUpper(name)
		for _, r := range redirects {
			if up == r {
				return name
			}
		}
		if strings.HasPrefix(up, "GIT_CONFIG") {
			return name
		}
	}
	return ""
}

// arming is a run of arm or armed: the clone's top, its git, the hooks
// folder, and where it writes.
type arming struct {
	name   string
	folder string
	git    gitrun.Git
	top    string
	stdout io.Writer
	stderr io.Writer
}

// runArm runs arm or armed, name, with args after it, in the folder dir.
func runArm(ctx context.Context, name, dir string, environ, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("hook "+name, flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	folder := fl.String("hooks", "hooks", "")
	usageErr := func(err error) int {
		fmt.Fprintf(stderr, "hatch hook %s: %v\n", name, err)
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if err := fl.Parse(args); err != nil {
		return usageErr(err)
	}
	if fl.NArg() > 0 {
		return usageErr(fmt.Errorf("takes no argument, and %q is one", fl.Arg(0)))
	}
	if !local(*folder) || *folder == "." {
		return usageErr(errors.New("--hooks is a folder from the top of the tree: relative, clean, with / and no .."))
	}
	a := &arming{name: name, folder: *folder, stdout: stdout, stderr: stderr}
	if v := redirected(environ); v != "" {
		return a.refuse("%s is set: it could point git at another repository or another config, so what %s reads or writes is not this clone's: unset it", v, name)
	}
	gp, err := gitrun.Find()
	if err != nil {
		fmt.Fprintf(stderr, "hatch hook %s: %v\n", name, err)
		return exitNoGit
	}
	a.git = gitrun.Git{Path: gp, Timeout: readTimeout, MaxOutput: readMaxBytes}
	if a.top, err = a.git.Top(ctx, dir); err != nil {
		return a.refuse("no work tree here: %v", err)
	}
	if same, err := sameFolder(a.top, dir); err != nil {
		return a.refuse("%v", err)
	} else if !same {
		return a.refuse("git's top level here is %s, not this folder: run it from the top of the clone's work tree", a.top)
	}
	for _, h := range hookNames {
		if err := a.regular(h); err != nil {
			return a.refuse("%v", err)
		}
	}
	values, err := a.hooksPath(ctx)
	if err != nil {
		return a.refuse("%v", err)
	}
	if name == "arm" {
		return a.arm(ctx, values)
	}
	return a.armed(ctx, values)
}

func (a *arming) refuse(format string, v ...any) int {
	fmt.Fprintf(a.stderr, "hatch hook %s: refused: "+format+"\n", append([]any{a.name}, v...)...)
	return exitRefused
}

// sameFolder is whether a and b are one folder, by the file system's own
// identity, so a link or another spelling of one path is the same.
func sameFolder(a, b string) (bool, error) {
	fa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(fa, fb), nil
}

// regular holds the hook name, in the hooks folder, to a regular file of the
// work tree: each folder on its way is a folder and not a link or a junction,
// and the hook itself is a regular file, not a link.
func (a *arming) regular(name string) error {
	rel := a.folder + "/" + name
	at := a.top
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		at = filepath.Join(at, p)
		fi, err := os.Lstat(at)
		if err != nil {
			return fmt.Errorf("%s is not a file of this work tree: %w", rel, gitrun.Bare(err))
		}
		last := i == len(parts)-1
		switch {
		case !last && fi.Mode().Type() != fs.ModeDir:
			return fmt.Errorf("%s is not a file of this work tree: %s is a link or not a folder", rel, strings.Join(parts[:i+1], "/"))
		case last && !fi.Mode().IsRegular():
			return fmt.Errorf("%s is a link or not a regular file, so the hook git runs is not the one committed", rel)
		}
	}
	return nil
}

// hooksPath is core.hooksPath as this clone's own config holds it: each
// value of the local config, then each of the worktree's, which git reads
// last when extensions.worktreeConfig is on, and is the local one when not.
// hatch's git reads set core.hooksPath on the command line, and neither scope
// reads it, nor any config of the host's.
func (a *arming) hooksPath(ctx context.Context) ([]string, error) {
	all, err := a.values(ctx, "--local", "core.hooksPath")
	if err != nil {
		return nil, err
	}
	on, err := a.values(ctx, "--local", "--type=bool", "extensions.worktreeConfig")
	if err != nil {
		return nil, err
	}
	if len(on) > 0 && on[len(on)-1] == "true" {
		wt, err := a.values(ctx, "--worktree", "core.hooksPath")
		if err != nil {
			return nil, err
		}
		all = append(all, wt...)
	}
	return all, nil
}

// values is each value of the config key, the last of args, in the scope
// and the type the args before it give: none when the key is unset.
func (a *arming) values(ctx context.Context, args ...string) ([]string, error) {
	key := args[len(args)-1]
	res, err := a.git.Run(ctx, a.top, append(append([]string{"config"}, args[:len(args)-1]...), "--get-all", key)...)
	if err != nil {
		return nil, err
	}
	switch res.Code {
	case 0:
		var vals []string
		for _, v := range strings.Split(strings.TrimRight(string(res.Stdout), "\n"), "\n") {
			vals = append(vals, strings.TrimSuffix(v, "\r"))
		}
		return vals, nil
	case 1:
		return nil, nil
	default:
		return nil, fmt.Errorf("git config %s exited %d: %s", key, res.Code, strings.TrimSpace(string(res.Stderr)))
	}
}

// arm sets core.hooksPath to the folder in the clone's config, which its
// worktrees share, when no value is set or each is the folder already; any
// other value is a refusal, and nothing is written.
func (a *arming) arm(ctx context.Context, values []string) int {
	for _, v := range values {
		if v != a.folder {
			return a.refuse("core.hooksPath is already %q, not %s: arm sets %s alone and never replaces another value; a person looks at it first", v, a.folder, a.folder)
		}
	}
	if len(values) == 0 {
		res, err := a.git.Run(ctx, a.top, "config", "--local", "core.hooksPath", a.folder)
		if err != nil {
			return a.refuse("%v", err)
		}
		if res.Code != 0 {
			return a.refuse("git config exited %d: %s", res.Code, strings.TrimSpace(string(res.Stderr)))
		}
	}
	fmt.Fprintf(a.stdout, "hatch hook arm: armed: pre-commit and pre-push of %s/ run in this clone and its worktrees (hatch hook armed proves it)\n", a.folder)
	return exitDone
}

// armed answers whether git runs the committed hooks here: core.hooksPath is
// the folder, one value, and each hook is committed with mode 100755.
func (a *arming) armed(ctx context.Context, values []string) int {
	no := func(format string, v ...any) int {
		fmt.Fprintf(a.stdout, "hatch hook armed: not armed: "+format+"\n", v...)
		return exitNotArmed
	}
	switch {
	case len(values) == 0:
		return no("core.hooksPath is unset, so no committed hook runs in this clone: run hatch hook arm")
	case len(values) > 1 || values[0] != a.folder:
		return no("core.hooksPath is %q, not %s alone, so the committed hooks are not what git runs in this clone: run hatch hook arm", values, a.folder)
	}
	for _, h := range hookNames {
		rel := a.folder + "/" + h
		out, err := a.git.Out(ctx, a.top, "ls-files", "--stage", "--", rel)
		if err != nil {
			return a.refuse("%v", err)
		}
		if mode, _, _ := strings.Cut(out, " "); mode != "100755" {
			if out == "" {
				return no("%s is not committed, so a clone has no such hook", rel)
			}
			return no("%s is committed with mode %s, not 100755, so git would not run it", rel, mode)
		}
	}
	fmt.Fprintf(a.stdout, "hatch hook armed: armed: pre-commit and pre-push of %s/ run in this clone\n", a.folder)
	return exitDone
}
