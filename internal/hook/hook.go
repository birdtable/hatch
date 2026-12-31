// Package hook is a git hook runner: git's pre-commit and pre-push hooks are
// each one committed line that runs hatch hook, which runs the caller's task
// with an environment cut to an allowlist, bounded in time and output, and,
// at a push, on each tree pushed: the clean checkout's in place, and any
// other in a throwaway worktree of its commit. hatch hook arm installs
// origin/main's hooks into the clone's git dir and points the clone there, so
// no branch's own hooks run, and hatch hook armed proves git runs that copy.
// A pre-push line with no task is hatch's shim's (internal/shim): the hook
// then runs its own push check, so a library changes it by moving its pin.
//
// Built on: the standard library, go-proc's proc.Run (the task and go env,
// each killed tree and all at its bounds), internal/gitrun (every git call, through
// go-gitrun's typed verbs, the throwaway tree's worktree removal and
// merge-tree among them), and go-files'
// appdirs.Temp, confine.MkdirFresh and confine.LinkFolder (the throwaway
// tree's fresh folder and its link to --tools).
// Adds: git's pre-push ref lines read, a push that only deletes passed, the
// hook sources a pushed commit must carry, the refusal of an index that hides
// a change, the throwaway tree and its removal, --isolated, --prepare and
// --merges-into, the allowlist, GOENV off with the go-private
// values from the person's own go env, and the exit code of a task that did
// not run to its end, and the built-in push check with its pin and its time.
// Configured by: the caller, in the flags of the committed hook line, which
// is itself one of the hook sources a pushed commit is held to; a line with no
// task runs the built-in check, which reads the pin and nothing else.
package hook

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"
	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/shim"
)

// FullVar is the variable the task gets at a push when --full-when is given:
// 1 when that ref is pushed, else 0.
const FullVar = "HATCH_HOOK_FULL"

// RefsVar is the variable the task gets at a push: the refs pushed whose tree the run is on, as
// <local sha>:<remote sha>:<remote ref name> triples joined by commas, a remote sha of all zeros for a ref the
// remote does not hold, and the name (the one the push publishes) as lower-case hex of its bytes, so a comma in it
// cannot join two. A ref that is only deleted is left out. hatch leak reads the pushed range and the names from it.
const RefsVar = "HATCH_HOOK_REFS"

const (
	exitDone    = 0
	exitRefused = 2
	exitUsage   = 2
	exitNoGit   = 3

	// defaultTimeout ends a task that hangs. It is a backstop, not a budget.
	defaultTimeout = 30 * time.Minute
	// maxOutput is the most of each stream of the task that is kept: a task
	// that writes more is ended, and the hook says so.
	maxOutput = 64 << 20

	readTimeout  = 2 * time.Minute
	readMaxBytes = 64 << 20
)

const usage = `usage: hatch hook pre-commit [--keep <names>] [--tools <folder>] [--timeout <duration>] -- <task> [args]
       hatch hook pre-push --remote=<name> --url=<url> --sources <paths> [--keep <names>] [--tools <folder>]
                           [--full-when <ref>] [--isolated] [--merges-into <ref>] [--prepare <arg>]
                           [--timeout <duration>] -- <task> [args]
       hatch hook pre-push [<remote> <url>] [--remote=<name> --url=<url>]
       hatch hook arm [--hooks <folder>] [--from <ref>] [--tool <modfile>]
                      [--worktree-hatch <path> [--worktree-hatch-remedy <words>]]
       hatch hook armed [--hooks <folder>] [--from <ref>] [--tool <modfile>]
       hatch hook shim

A hook is one committed line:
exec <hatch> hook pre-push --remote="$1" --url="$2" --sources ... -- <task> [args].
The task runs at the top of the work tree, with no stdin.

git's remote name and url are the values of --remote and --url, each in one argument with =. A pre-push line also takes
them as its first two arguments, bare and in git's order, as "$@" passes them, with no flags for them beside
them or with both flags, which must agree, and then the line may carry a task and its flags. A third bare argument, one bare argument, one of the
flags beside the bare pair, a flag that disagrees, and a value that starts with - are exit 2.

pre-push with no other flag and no -- is the built-in push check, as the shim hatch hook shim prints runs
it. It holds each pushed commit to the checkout's tools/hatch.mod, tools/hatch.sum and hook file,
keeps GRAGAS_NAMES_FILE, HATCH_ALLOW_HOOKS, HATCH_ALLOW_LEAK_RULES and HATCH_MOUNTS besides the allowlist, and on each
pushed tree refuses a tools/hatch.mod that is no release pin (a replace, or hatch or another
github.com/birdtable module at a pseudo-version or a pre-release), then runs this hatch:
leak --names-list-env GRAGAS_NAMES_FILE, then fmt --dir .
The checks of one push get 60s in all, and a push that runs past it is refused; building the pinned
gitleaks comes first and is not counted.

--sources      pre-push: the files, from the top of the tree and separated by commas, that a pushed
               commit must carry as the work tree holds them: the hook files and what they run (the
               module files that pin hatch among them). A commit that carries others is refused, and
               each must be in the work tree. This holds the push to the checkout: it does not hold it to the
               armed ref, and a hook that must not be the branch's own runs from hatch hook arm's install.
               The hook file that runs, when core.hooksPath puts it in the tree and git tracks it, is held
               too, named or not
--keep         names of variables, separated by commas, the task gets besides the allowlist, in any case;
               a GIT_ name and a name hatch sets are refused
--tools        a folder, from the top of the tree, whose bin folder goes first on the task's PATH; at a
               push, it is linked at the same path into each throwaway tree
--full-when    pre-push: the task gets HATCH_HOOK_FULL=1 when this ref (refs/...) is pushed, else 0
--isolated     pre-push: every pushed tree runs in a throwaway tree, the clean HEAD's too, so no file
               git ignores reaches the task
--merges-into  pre-push: a pushed commit that does not merge into this ref (origin/main, say) is
               refused, with the files that conflict; a ref that names no commit is refused too
--prepare      pre-push: in a throwaway tree, the task runs first with its last argument swapped for
               this one (task pre-push runs as task <arg>: an offline install, say); a failure there
               is a refusal
--timeout      the task is killed, tree and all, at this time (default 30m)

The allowlist is the variables a program needs to run on this system and the home-folder ones, as
go-proc names them, GOPRIVATE, GONOPROXY and GONOSUMDB (the caller's, else the person's own go env
file), and --keep's. The task also gets GOENV=off and GIT_OPTIONAL_LOCKS=0; pre-commit's task gets
the GIT_INDEX_FILE git names, made absolute, and pre-push's never does. Each stream of the task is
kept up to 64 MiB, and a task that writes more is ended.

pre-push reads git's lines on stdin, <local ref> <local sha> <remote ref> <remote sha>, and passes
over a line that is not one. A push that only deletes runs no task. Every pushed commit must carry
the --sources as the work tree holds them, and no index entry may be marked assume-unchanged or
skip-worktree; anything else is refused, and no task runs. Each pushed tree runs the task once. The
clean checkout's (HEAD's tree, with no change and no untracked file git does not ignore) runs at the
top of the work tree, unless --isolated is given. Any other, another commit's or a changed HEAD's,
runs in a throwaway tree: a detached git worktree in a fresh folder of the account's temp folder,
removed after the run, pass or fail. A file git ignores is not read at the top, and does reach the
task there; so pre-push's task gets GOWORK=off unless the tree it runs in tracks go.work, and
-mod=readonly at the end of GOFLAGS unless it tracks vendor/modules.txt.

exit codes of hatch hook:
  the task's own, when it ran to its end; at a push of several trees, the first one's that is not 0
  0  a push that only deletes
  2  a usage error; a refusal; a task that did not run to its end (its timeout, its output cap, a
     signal) or could not be found; a throwaway tree that could not be made or removed
  3  git not found on PATH

` + armUsage

// Run runs the hook args names in the work tree dir is in, with environ, the
// environment git gave the hook, and stdin, git's ref lines at a push. It
// returns the exit code.
func Run(ctx context.Context, dir string, environ, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "shim" {
		if _, err := io.WriteString(stdout, shim.Text); err != nil {
			fmt.Fprintf(stderr, "hatch hook shim: %v\n", err)
			return exitRefused
		}
		return exitDone
	}
	if len(args) > 0 && (args[0] == "arm" || args[0] == "armed") {
		return runArm(ctx, args[0], dir, environ, args[1:], stdout, stderr)
	}
	c, err := parse(args)
	if err != nil {
		if err != errUsage {
			fmt.Fprintf(stderr, "hatch hook: %v\n", err)
		}
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	h, code := newHook(ctx, c, dir, environ, stdout, stderr)
	if h == nil {
		return code
	}
	if c.name == "pre-commit" {
		return h.preCommit(ctx)
	}
	return h.prePush(ctx, stdin)
}

// errUsage is a call that is only the usage.
var errUsage = errors.New("usage")

// call is what the hook line asks for.
type call struct {
	name     string
	task     []string
	sources  []string
	keep     []string
	tools    string
	fullWhen string
	isolated bool
	merges   string // --merges-into's ref
	prepare  string
	timeout  time.Duration
	builtin  bool // no task: hatch's own push check, as the shim runs it
}

// parse reads the hook line: the hook's name and its flags, then -- and the
// task. git passes pre-push the remote's name and url: the flags --remote and --url
// carry them, and so do two bare leading arguments, on any pre-push line.
// A value that starts with - is never taken as a bare one. A pre-push line
// with no task and no other flag is the shim's.
func parse(args []string) (call, error) {
	var c call
	if len(args) == 0 || (args[0] != "pre-commit" && args[0] != "pre-push") {
		return c, errUsage
	}
	c.name = args[0]
	line := args[1:]
	sep := slices.Index(line, "--")
	if sep >= 0 {
		line, c.task = line[:sep], line[sep+1:]
	}
	// git's own call, which a hook forwarding "$@" repeats: the remote's name and the url, bare, ahead of any flag.
	// Only the first two arguments and only when neither starts with -, so a remote named like a flag stays a flag
	// to the parser and is refused with the rest below.
	var bare []string
	for c.name == "pre-push" && len(bare) < 2 && len(line) > 0 && !strings.HasPrefix(line[0], "-") {
		bare, line = append(bare, line[0]), line[1:]
	}
	fl := flag.NewFlagSet("hook", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	var remote, url, sources, keep string
	fl.StringVar(&remote, "remote", "", "")
	fl.StringVar(&url, "url", "", "")
	fl.StringVar(&sources, "sources", "", "")
	fl.StringVar(&keep, "keep", "", "")
	fl.StringVar(&c.tools, "tools", "", "")
	fl.StringVar(&c.fullWhen, "full-when", "", "")
	fl.BoolVar(&c.isolated, "isolated", false, "")
	fl.StringVar(&c.merges, "merges-into", "", "")
	fl.StringVar(&c.prepare, "prepare", "", "")
	fl.DurationVar(&c.timeout, "timeout", defaultTimeout, "")
	if err := fl.Parse(line); err != nil {
		return c, errUsage
	}
	given := map[string]bool{}
	fl.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case c.name == "pre-commit" && fl.NArg() > 0:
		return c, errors.New("pre-commit takes no argument")
	case fl.NArg() > 0 || len(bare) == 1:
		return c, errors.New(`pre-push takes git's remote and url, both or neither: as its first two arguments, or as --remote="$1" --url="$2"`)
	case strings.HasPrefix(remote, "-") || strings.HasPrefix(url, "-"):
		return c, errors.New("--remote and --url are git's remote name and url, and one that starts with - is refused: rename the remote")
	case len(bare) == 2 && (given["remote"] && remote != bare[0] || given["url"] && url != bare[1]):
		return c, errors.New("--remote and --url differ from git's remote and url given as the first two arguments")
	}
	// The shim's line: nothing but git's two values, each in one argument or bare, or nothing at all.
	if sep < 0 && c.name == "pre-push" && len(line) == len(given) &&
		(len(given) == 0 && len(bare) != 1 || len(given) == 2 && given["remote"] && given["url"]) {
		return shimCall(), nil
	}
	if len(bare) == 2 {
		given["remote"], given["url"] = true, true
	}
	switch {
	case len(c.task) == 0:
		return c, errors.New("the task is given after --, and none is")
	case c.name == "pre-commit" && (given["remote"] || given["url"] || sources != "" || c.fullWhen != "" || c.isolated || c.merges != "" || c.prepare != ""):
		return c, errors.New("--remote, --url, --sources, --full-when, --isolated, --merges-into and --prepare are pre-push's")
	// Both, so that a line passing git's arguments bare is refused even when each reads as a flag.
	case c.name == "pre-push" && !(given["remote"] && given["url"]):
		return c, errors.New(`pre-push needs --remote="$1" and --url="$2", git's remote and url`)
	case strings.HasPrefix(c.merges, "-"):
		return c, errors.New("--merges-into names a ref, and none starts with -")
	case c.name == "pre-push" && sources == "":
		return c, errors.New("pre-push needs --sources: the files a pushed commit must carry as the work tree holds them")
	case c.timeout <= 0:
		return c, errors.New("--timeout must be more than zero")
	case c.fullWhen != "" && !strings.HasPrefix(c.fullWhen, "refs/"):
		return c, errors.New("--full-when names a full ref, refs/...")
	case c.tools != "" && !local(c.tools):
		return c, errors.New("--tools is a folder from the top of the tree: relative, clean, with no ..")
	}
	var err error
	if sources != "" {
		if c.sources, err = list("--sources", sources); err != nil {
			return c, err
		}
		for _, s := range c.sources {
			if !local(s) {
				return c, fmt.Errorf("--sources: %q is not a path from the top of the tree: relative, clean, with / and no ..", s)
			}
		}
	}
	if keep != "" {
		if c.keep, err = list("--keep", keep); err != nil {
			return c, err
		}
		for _, k := range c.keep {
			if err := keepable(k); err != nil {
				return c, err
			}
		}
	}
	return c, nil
}

// list is s split at its commas, none empty.
func list(flagName, s string) ([]string, error) {
	items := strings.Split(s, ",")
	if slices.Contains(items, "") {
		return nil, fmt.Errorf("%s holds an empty item", flagName)
	}
	return items, nil
}

// local is whether p, with / between its parts, names a path inside the tree
// as written: relative, clean, and with no .. part.
func local(p string) bool {
	return path.Clean(p) == p && !strings.Contains(p, `\`) && filepath.IsLocal(filepath.FromSlash(p))
}

// set are the names hatch sets for the task, which --keep cannot hand on.
func set() []string {
	return []string{"GOENV", "GOWORK", "GIT_OPTIONAL_LOCKS", "GIT_INDEX_FILE", FullVar, RefsVar}
}

// keepable is nil for a name --keep may hand on.
func keepable(k string) error {
	switch {
	case strings.ContainsAny(k, "= \t"):
		return fmt.Errorf("--keep: %q is not a variable's name", k)
	case slices.ContainsFunc(set(), func(n string) bool { return strings.EqualFold(n, k) }):
		return fmt.Errorf("--keep: %s is set by hatch, not kept", k)
	case len(k) >= 4 && strings.EqualFold(k[:4], "GIT_"):
		return fmt.Errorf("--keep: %s is git's, which no hook hands on", k)
	}
	return nil
}

// hook is a run of a hook in the work tree at top.
type hook struct {
	c              call
	top            string
	git            gitrun.Git
	program        string   // the task's program, found
	env            []string // the allowlist, GOENV=off and the PATH, for every task
	index          string   // pre-commit's GIT_INDEX_FILE, absolute, or ""
	stdout, stderr io.Writer
	b              builtin       // the built-in push check, when c.builtin
	left           time.Duration // what is left of b.budget for this push
	cut            bool          // the last run was ended by its context's deadline
}

// newHook finds git, the top of the work tree, the allowlisted environment and
// the task's program. A nil hook comes with the exit code, its reason printed.
func newHook(ctx context.Context, c call, dir string, environ []string, stdout, stderr io.Writer) (*hook, int) {
	refuse := func(err error) (*hook, int) {
		fmt.Fprintf(stderr, "hatch hook %s: refused: %v\n", c.name, err)
		if errors.Is(err, gitrun.ErrNoGit) {
			return nil, exitNoGit
		}
		return nil, exitRefused
	}
	g, err := gitrun.Open(readTimeout, readMaxBytes)
	if err != nil {
		return refuse(err)
	}
	h := &hook{c: c, git: g, stdout: stdout, stderr: stderr}
	if h.top, err = h.git.Top(ctx, dir); err != nil {
		return refuse(fmt.Errorf("no work tree: %w", err))
	}
	if c.name == "pre-commit" {
		if h.index, err = absIndex(dir, environ); err != nil {
			return refuse(err)
		}
	}
	if c.name == "pre-push" {
		own, err := h.ownFile(ctx)
		if err != nil {
			return refuse(err)
		}
		if own != "" && !slices.Contains(h.c.sources, own) {
			h.c.sources = append(slices.Clone(h.c.sources), own)
		}
	}
	for _, s := range h.c.sources {
		if _, err := os.Lstat(filepath.Join(h.top, filepath.FromSlash(s))); err != nil {
			return refuse(fmt.Errorf("--sources: %s is not in the work tree, so no pushed commit can be held to it: %w", s, gitrun.Bare(err)))
		}
	}
	if h.env, err = allowed(ctx, environ, c.keep); err != nil {
		return refuse(err)
	}
	if c.tools != "" {
		h.env = pathFirst(h.env, filepath.Join(h.top, filepath.FromSlash(c.tools), "bin"))
	}
	if c.builtin {
		h.b = selfCheck()
		h.left = h.b.budget
		if h.program, err = h.b.program(); err != nil {
			return refuse(fmt.Errorf("the running hatch cannot be found: %w", err))
		}
	} else if h.program, err = find(h.top, c.task[0], h.env); err != nil {
		return refuse(err)
	}
	return h, exitDone
}

// ownFile is the file git runs for this hook, from the top of the tree with /
// between its parts, when core.hooksPath puts it in the tree and git tracks it,
// else "": a pushed commit is always held to the hook file that runs, besides
// what --sources names.
//
// hatch's own git reads set core.hooksPath to /dev/null on the command line,
// so git's answer for its hooks folder there is that: the value read is the
// last one of the files git reads, past that command-line one. A relative
// value is from the top of the tree; one that leads out of it, or names the
// home with ~, holds no file the tree can carry.
func (h *hook) ownFile(ctx context.Context) (string, error) {
	paths, err := h.git.R.HooksPaths(ctx, h.top)
	if err != nil {
		return "", fmt.Errorf("git cannot name its hooks folder: %w", err)
	}
	dir := ""
	for _, p := range paths {
		if p.Scope != gg.ScopeCommand {
			dir = p.Value
		}
	}
	if dir == "" || strings.HasPrefix(dir, "~") {
		return "", nil
	}
	if filepath.IsAbs(dir) {
		// git gives the top with its links resolved, so a hooks path written
		// through a link (/var for /private/var on macOS) is resolved too,
		// or it would lead out of the tree and its hook file go unheld.
		top := h.top
		if real, err := filepath.EvalSymlinks(top); err == nil {
			top = real
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		r, err := filepath.Rel(top, dir)
		if err != nil {
			return "", nil
		}
		dir = r
	}
	rel := path.Join(filepath.ToSlash(dir), h.c.name)
	if !local(rel) {
		return "", nil
	}
	tracked, err := h.git.Read(ctx, h.top, []string{"ls-files", "--"}, gitrun.Spec, rel)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(tracked) == "" {
		return "", nil
	}
	return rel, nil
}

// absIndex is the GIT_INDEX_FILE of environ, found in any case, made absolute
// against dir, or "" when it names none. git names an index to pre-commit, a
// temporary one under git commit -a or with paths, and the staged checks read
// the stage the commit is built from.
func absIndex(dir string, environ []string) (string, error) {
	index := valueOf(environ, "GIT_INDEX_FILE")
	if index == "" || filepath.IsAbs(index) {
		return index, nil
	}
	abs, err := filepath.Abs(filepath.Join(dir, index))
	if err != nil {
		return "", fmt.Errorf("GIT_INDEX_FILE cannot be made absolute: %w", err)
	}
	return abs, nil
}

// find is the task's program: a path with a separator is read from the top of
// the tree (an absolute one as it is), and a bare name is looked for in each
// absolute folder of env's PATH in turn, which --tools puts first. exec.LookPath
// of a path finds the program with the system's own suffix where there is one.
func find(top, name string, env []string) (string, error) {
	if strings.ContainsAny(name, `/\`) {
		p := name
		if !filepath.IsAbs(p) {
			p = filepath.Join(top, filepath.FromSlash(name))
		}
		found, err := exec.LookPath(p)
		if err != nil {
			return "", fmt.Errorf("the task's program %s is not there: build it, then run git again (%w)", name, err)
		}
		return found, nil
	}
	for _, d := range filepath.SplitList(valueOf(env, "PATH")) {
		if !filepath.IsAbs(d) {
			continue
		}
		if found, err := exec.LookPath(filepath.Join(d, name)); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("the task's program %s is on no folder of the PATH", name)
}

// preCommit runs the task at the top of the tree, with the index git names.
func (h *hook) preCommit(ctx context.Context) int {
	env := h.env
	if h.index != "" {
		env = append(slices.Clone(env), "GIT_INDEX_FILE="+h.index)
	}
	return h.runTask(ctx, h.top, h.program, env)
}

// pushed is what pre-push makes of git's ref lines.
type pushed struct {
	seen    int               // the trees pushed, each once
	here    bool              // a pushed tree is the clean checkout's, and runs there
	away    []string          // a commit whose tree runs in a throwaway tree, one a tree
	deleted []string          // the refs that are only deleted
	full    string            // FullVar's value: "1" when --full-when's ref is pushed
	refs    map[string]string // RefsVar's value for the run on the clean checkout (key "") or on a commit in a throwaway tree
}

// prePush reads the ref lines, and runs the task once for each pushed tree:
// at the top for the clean checkout's, unless --isolated, and in a throwaway
// tree for each other. A push that only deletes runs none. The first run that
// is not 0 ends the push with its code, and the trees after it do not run.
func (h *hook) prePush(ctx context.Context, stdin io.Reader) int {
	p, err := h.read(ctx, stdin)
	if err != nil {
		fmt.Fprintf(h.stderr, "hatch hook pre-push: refused: %v\n", err)
		return exitRefused
	}
	if p.seen == 0 && len(p.deleted) > 0 {
		fmt.Fprintf(h.stdout, "hatch hook pre-push: only deletes %s; no code to check\n", strings.Join(p.deleted, " "))
		return exitDone
	}
	if p.seen == 0 {
		// git gave no ref line: the task runs as for the checkout, at the
		// top, or under --isolated on HEAD in a throwaway tree.
		if !h.c.isolated {
			p.here = true
		} else if head, err := h.git.Commit(ctx, h.top, "HEAD"); err != nil {
			fmt.Fprintf(h.stderr, "hatch hook pre-push: refused: git gave no ref line and there is no HEAD to run --isolated on\n")
			return exitRefused
		} else {
			p.away = []string{strings.TrimSpace(head)}
		}
	}
	if err := h.oldWorktreeHatch(ctx); err != nil {
		say(h.stderr, "hatch hook pre-push: refused: %v\n", err)
		return exitRefused
	}
	if p.here {
		env, err := h.goBuild(ctx, h.top, h.env)
		if err != nil {
			fmt.Fprintf(h.stderr, "hatch hook pre-push: refused: %v\n", err)
			return exitRefused
		}
		if h.c.fullWhen != "" {
			env = append(env, FullVar+"="+p.full)
		}
		if pushedRefs := p.refs[""]; pushedRefs != "" {
			env = append(env, RefsVar+"="+pushedRefs)
		}
		if code := h.runTask(ctx, h.top, h.program, env); code != exitDone {
			return code
		}
	}
	for _, sha := range p.away {
		if code := h.away(ctx, sha, p.full, p.refs[sha]); code != exitDone {
			return code
		}
	}
	return exitDone
}

// addRef adds a pushed ref, as its two shas and its remote name in hex, to the run key names.
func (p *pushed) addRef(key, local, remote, name string) {
	pair := local + ":" + remote + ":" + hex.EncodeToString([]byte(name))
	if p.refs[key] != "" {
		pair = p.refs[key] + "," + pair
	}
	p.refs[key] = pair
}

// firstPushOf is the one commit a first push may carry from an armed clone,
// the commit it was armed from, or "" when this is no such push.
func (h *hook) firstPushOf(ctx context.Context) (string, error) {
	common, err := h.git.Read(ctx, h.top, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, gitrun.Expr)
	if err != nil {
		return "", fmt.Errorf("git cannot name the clone's git dir: %w", err)
	}
	return armedForFirstPush(ctx, h.git, h.top, filepath.Join(filepath.FromSlash(strings.TrimSpace(common)), installName))
}

// read reads git's ref lines, one a ref: <local ref> <local sha> <remote
// ref> <remote sha>. A line that is not four fields with a full sha is passed
// over. A commit whose hook sources differ from the work tree's is refused,
// whatever else is pushed.
func (h *hook) read(ctx context.Context, stdin io.Reader) (pushed, error) {
	p := pushed{full: "0", refs: map[string]string{}}
	keyOf := map[string]string{} // a tree's key in p.refs
	head, err := h.git.Read(ctx, h.top, []string{"rev-parse", "--verify", "--quiet", "--end-of-options"}, gitrun.Expr, "HEAD^{tree}")
	if err != nil {
		head = ""
	}
	head = strings.TrimSpace(head)
	status, err := h.git.R.Status(ctx, h.top)
	if err != nil {
		return p, err
	}
	clean := status.Staged+status.Changed+status.Untracked+status.Unmerged == 0
	hidden, err := h.hidden(ctx)
	if err != nil {
		return p, err
	}
	first, err := h.firstPushOf(ctx)
	if err != nil {
		return p, err
	}
	var into string // --merges-into's commit, read at the first pushed sha
	seen := map[string]bool{}
	lines := bufio.NewScanner(stdin)
	for lines.Scan() {
		f := strings.Fields(lines.Text())
		if len(f) != 4 || !fullSha(f[1]) {
			continue
		}
		sha, ref := f[1], f[2]
		if strings.Trim(sha, "0") == "" {
			p.deleted = append(p.deleted, ref)
			continue
		}
		obj := sha
		// An annotated tag is pushed as its tag object, whose sha is no commit: read the commit it names.
		peeled, err := h.git.Commit(ctx, h.top, sha)
		if err != nil {
			return p, fmt.Errorf("the pushed object %s of %s is no commit and names none: %w", sha, ref, err)
		}
		sha = peeled
		if first != "" && sha != first {
			return p, fmt.Errorf("origin holds no ref, and this clone was armed from %s, not from %s, which %s pushes: a first push is of the armed commit alone: run hatch hook arm --from %s, then push again", first, sha, ref, sha)
		}
		// The task and leak are given the object pushed (an annotated tag's own text is read by leak), and this
		// hook reads the commit it names for its own checks.
		if hidden != "" {
			return p, fmt.Errorf("the index marks %s assume-unchanged or skip-worktree, so git reads neither its change nor whether the hook sources differ, and the task would not run on what is pushed: clear the flag (git update-index --no-assume-unchanged --no-skip-worktree), or push from a checkout with none", hidden)
		}
		if err := h.sameSources(ctx, sha); err != nil {
			return p, err
		}
		if err := h.mergeable(ctx, sha, &into); err != nil {
			return p, err
		}
		tree, err := h.git.Read(ctx, h.top, []string{"rev-parse", "--verify", "--end-of-options"}, gitrun.Expr, sha+"^{tree}")
		if err != nil {
			return p, err
		}
		tree = strings.TrimSpace(tree)
		if h.c.fullWhen != "" && ref == h.c.fullWhen {
			p.full = "1"
		}
		if seen[tree] {
			p.addRef(keyOf[tree], obj, f[3], ref)
			continue
		}
		seen[tree] = true
		p.seen++
		if tree == head && clean && !h.c.isolated {
			p.here = true
			keyOf[tree] = ""
		} else {
			p.away = append(p.away, sha)
			keyOf[tree] = sha
		}
		p.addRef(keyOf[tree], obj, f[3], ref)
	}
	if err := lines.Err(); err != nil {
		return p, fmt.Errorf("git's ref lines cannot be read: %w", err)
	}
	return p, nil
}

// hidden is the first path the index marks assume-unchanged or skip-worktree,
// or "" when it marks none. git status and git diff trust both flags and do
// not read such a file, so a change to it is seen by neither the clean check
// nor sameSources. git ls-files -v tags an assume-unchanged entry in lower
// case and a skip-worktree one S (s for both). A sparse checkout sets
// skip-worktree too, and its work tree is not the pushed tree either.
func (h *hook) hidden(ctx context.Context) (string, error) {
	out, err := h.git.Read(ctx, h.top, []string{"ls-files", "-v", "-z"}, gitrun.Spec)
	if err != nil {
		return "", fmt.Errorf("git cannot list the index's flags: %w", err)
	}
	for _, entry := range strings.Split(out, "\x00") {
		tag, name, ok := strings.Cut(entry, " ")
		if !ok || len(tag) != 1 {
			continue
		}
		if c := tag[0]; c == 'S' || (c >= 'a' && c <= 'z') {
			return name, nil
		}
	}
	return "", nil
}

// goBuild is a copy of env that keeps go off the two files git may ignore
// that change what go builds, so the push would not carry them, in the tree
// at dir, the top of the work tree or a throwaway one: GOWORK=off
// unless dir tracks go.work (an untracked one there or in a
// folder above), and -mod=readonly at the end of GOFLAGS unless it tracks
// vendor/modules.txt (an untracked vendor folder, which go would otherwise
// build from). readonly is appended to the GOFLAGS env holds, never in its
// place, and go takes the last -mod it is given.
func (h *hook) goBuild(ctx context.Context, dir string, env []string) ([]string, error) {
	out, err := h.git.Read(ctx, dir, []string{"ls-files", "-z", "--"}, gitrun.Spec, "go.work", "vendor/modules.txt")
	if err != nil {
		return nil, fmt.Errorf("git cannot say whether go.work and vendor/modules.txt are tracked: %w", err)
	}
	tracked := strings.Split(out, "\x00")
	env = slices.Clone(env)
	if !slices.Contains(tracked, "go.work") {
		env = append(env, "GOWORK=off")
	}
	if !slices.Contains(tracked, "vendor/modules.txt") {
		env = withGoFlag(env, "-mod=readonly", foldEnvNames)
	}
	return env, nil
}

// foldEnvNames is whether this system reads a variable's name in any case:
// Windows does, and macOS and Linux tell GOFLAGS from goflags.
var foldEnvNames = runtime.GOOS == "windows"

// withGoFlag is env with one GOFLAGS, the one go reads, with flag at its end,
// or GOFLAGS=flag when env has none. go reads the name as the system does: in
// any case when fold is set, and exactly GOFLAGS when not, so a goflags that
// the allowlist kept in another case is no GOFLAGS on macOS and Linux. When
// env holds the name twice, os/exec keeps the last entry and getenv reads the
// first, so every entry of the name is dropped and the last one's name and
// value come back once, at the end: each reader then sees the one value.
func withGoFlag(env []string, flag string, fold bool) []string {
	name, value := "GOFLAGS", ""
	kept := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && (k == "GOFLAGS" || fold && strings.EqualFold(k, "GOFLAGS")) {
			name, value = k, v
			continue
		}
		kept = append(kept, kv)
	}
	return append(kept, name+"="+strings.TrimSpace(value+" "+flag))
}

// fullSha is whether s is a full object name: 40 hex digits, or 64.
func fullSha(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

// sameSources is nil when sha carries the hook sources as the work tree holds
// them, which is what runs: go-gitrun's WorkDiffers answers whether they
// differ, and any error is refused too.
func (h *hook) sameSources(ctx context.Context, sha string) error {
	differs, err := h.git.R.WorkDiffers(ctx, h.top, sha, h.c.sources)
	switch {
	case err != nil:
		return fmt.Errorf("git diff of the hook sources: %w", err)
	case differs:
		return fmt.Errorf("%s carries hook sources (%s) that differ from the ones that run here, so push from a checkout of it (its hook differs)",
			h.short(ctx, sha), strings.Join(h.c.sources, ", "))
	}
	return nil
}

// short is sha's short name, or sha when git gives none.
func (h *hook) short(ctx context.Context, sha string) string {
	out, err := h.git.Read(ctx, h.top, []string{"rev-parse", "--short", "--end-of-options"}, gitrun.Expr, sha)
	if err != nil {
		return sha
	}
	return strings.TrimSpace(out)
}

// runTask runs the task, its program found as program, in dir with env, by
// run. pre-push says first what runs, and how a person skips it. With no task,
// the built-in push check runs on dir in its place.
func (h *hook) runTask(ctx context.Context, dir, program string, env []string) int {
	if h.c.builtin {
		return h.check(ctx, dir, env)
	}
	if h.c.name == "pre-push" {
		fmt.Fprintf(h.stdout, "hatch hook pre-push: running %s (git push --no-verify skips it)\n", strings.Join(h.c.task, " "))
	}
	return h.run(ctx, dir, program, h.c.task[1:], env)
}

// run runs program with args in dir with env and GIT_OPTIONAL_LOCKS=0, its
// output on the hook's streams, through proc.Run: its tree is killed whole at
// the timeout, past the output cap, and when ctx ends. It reads no stdin.
func (h *hook) run(ctx context.Context, dir, program string, args, env []string) int {
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      program,
		Args:      args,
		Dir:       dir,
		Env:       append(slices.Clone(env), "GIT_OPTIONAL_LOCKS=0"),
		Stdout:    h.stdout,
		Stderr:    h.stderr,
		Timeout:   h.c.timeout,
		MaxOutput: maxOutput,
		Drain:     proc.DefaultDrain,
	})
	h.cut = errors.Is(err, context.DeadlineExceeded)
	code, why := taskEnd(res, err)
	if why != "" {
		fmt.Fprintf(h.stderr, "hatch hook %s: the task %s\n", h.c.name, why)
	}
	return code
}

// taskEnd is the code the hook answers for a run of the task, and what it says
// of it: the task's own code when it ran to its end; exitRefused, with why, for
// a run that did not (its timeout, its output cap, ctx) and for a task that gave
// no code of its own, as one a signal ended does.
func taskEnd(res proc.Result, err error) (int, string) {
	var ended proc.Ended
	switch {
	case errors.As(err, &ended):
		return exitRefused, "did not run to its end: " + err.Error()
	case res.End == proc.EndSignal:
		return exitRefused, "was ended by a signal, and gave no exit code of its own"
	case err != nil:
		return exitRefused, "did not run to its end: " + err.Error()
	case res.Code < 0:
		return exitRefused, "was ended by a signal, and gave no exit code of its own"
	case res.End == proc.EndAbnormal:
		return exitRefused, fmt.Sprintf("ended abnormally (status %#x), and gave no exit code of its own", res.Status)
	}
	return res.Code, ""
}

// goPrivateNames are the variables goPrivate reads.
func goPrivateNames() []string { return []string{"GOPRIVATE", "GONOPROXY", "GONOSUMDB"} }

// allowedNames is the allowlist: the variables a program needs to run on this
// system (proc.Needed), each variable a program reads for the person's home,
// configuration, cache, state or temp folder (proc.HomeEnv's names), which hold
// go's caches and each tool's own settings, goPrivateNames, and keep. go-proc
// names the system's variables, so hatch holds no list of them.
func allowedNames(keep []string) []string {
	names := proc.Needed()
	for _, kv := range proc.HomeEnv(proc.NeutralDir()) {
		k, _, _ := strings.Cut(kv, "=")
		names = append(names, k)
	}
	return append(append(names, goPrivateNames()...), keep...)
}

// allowed is environ cut to allowedNames, matched in any case, with goPrivate's
// values in place of the caller's and GOENV off: go reads no file of variables
// for the task, the person's or one a caller names.
func allowed(ctx context.Context, environ, keep []string) ([]string, error) {
	names := allowedNames(keep)
	env := slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, k) })
	})
	private, err := goPrivate(ctx, env)
	if err != nil {
		return nil, err
	}
	return append(withoutVars(env, goPrivateNames()), append(private, "GOENV=off")...), nil
}

// goPrivate is goPrivateNames as go reads them under env, the allowlist, which
// holds no GOENV: the caller's own values, else the person's go env -w file at
// its default place under the home, never a file a caller names. go runs in
// proc.NeutralDir with GOTOOLCHAIN=local, so no go.mod there and no line of
// that file starts another toolchain.
func goPrivate(ctx context.Context, env []string) ([]string, error) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("go is not on PATH, and the hook reads %s from it", strings.Join(goPrivateNames(), ", "))
	}
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      goPath,
		Args:      append([]string{"env", "-json"}, goPrivateNames()...),
		Dir:       proc.NeutralDir(),
		Env:       append(slices.Clone(env), "GOTOOLCHAIN=local"),
		Timeout:   readTimeout,
		MaxOutput: 1 << 20,
		Drain:     proc.DefaultDrain,
	})
	if err != nil || res.Code != 0 {
		return nil, fmt.Errorf("go env %s did not answer (%v, exit %d): %s", strings.Join(goPrivateNames(), " "), err, res.Code, strings.TrimSpace(string(res.Stderr)))
	}
	return parseGoPrivate(res.Stdout)
}

// parseGoPrivate is go env -json's answer for goPrivateNames: each name that is
// set, as NAME=value, in goPrivateNames' order. Anything but a JSON object of
// strings is an error.
func parseGoPrivate(out []byte) ([]string, error) {
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		return nil, fmt.Errorf("go env %s: %w", strings.Join(goPrivateNames(), " "), err)
	}
	var vars []string
	for _, k := range goPrivateNames() {
		if v := got[k]; v != "" {
			vars = append(vars, k+"="+v)
		}
	}
	return vars, nil
}

// pathFirst is env with dir first on its PATH, joined with the system's own
// list separator. The PATH is found in any case and set once.
func pathFirst(env []string, dir string) []string {
	parts := []string{dir}
	if v := valueOf(env, "PATH"); v != "" {
		parts = append(parts, v)
	}
	return append(withoutVars(env, []string{"PATH"}), "PATH="+strings.Join(parts, string(os.PathListSeparator)))
}

// valueOf is the value of name in env, found in any case, or "".
func valueOf(env []string, name string) string {
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// withoutVars is env less each of names, in any case.
func withoutVars(env, names []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, k) })
	})
}
