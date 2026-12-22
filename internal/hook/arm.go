package hook

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	gg "github.com/birdtable/go-gitrun/gitrun"
	"github.com/birdtable/hatch/internal/gitrun"
)

// exitNotArmed is armed's answer for a clone git runs no installed hook in.
const exitNotArmed = 1

// installName is the folder of git's common dir that arm installs the hooks
// into: no checkout, merge or rebase writes there, so no branch changes what
// runs.
const installName = "hatch-hooks"

// armedHook is the hook a ref's hooks folder must hold, committed as a
// program, for arm to install it and armed to prove it.
const armedHook = "pre-push"

// defaultFrom is the ref arm and armed read when --from names none, and
// fromName the install's record of the commit arm installed from.
const (
	defaultFrom = "refs/remotes/origin/main"
	fromName    = "hatch.from"
)

// armedForFirstPush is the commit the install at installed was armed from,
// while origin/main names no commit and origin holds no ref, or "" otherwise:
// no record, a fetched origin/main, or an origin that holds a ref.
func armedForFirstPush(ctx context.Context, git gitrun.Git, top, installed string) (string, error) {
	record, err := os.ReadFile(filepath.Join(installed, fromName))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(string(record))
	if !fullSha(commit) {
		return "", fmt.Errorf("%s/%s holds no commit: run hatch hook arm", filepath.ToSlash(installed), fromName)
	}
	if _, err := git.Commit(ctx, top, defaultFrom); err == nil {
		return "", nil
	}
	login, err := gitrun.OpenLogin(readTimeout, readMaxBytes)
	if err != nil {
		return "", err
	}
	empty, err := gitrun.EmptyOrigin(ctx, login, top, defaultFrom)
	if err != nil || !empty {
		return "", err
	}
	return commit, nil
}

// armUsage is arm's and armed's part of the usage, after the hooks'.
const armUsage = `arm installs the hooks folder of a ref, origin/main's by default, into
hatch-hooks in the clone's git dir, with a hatch built from that ref's
commit beside them (hatch, and hatch.sha, the commit it was built from; a library, which has no cmd/hatch, gets the hatch its tools/hatch.mod pins, built from that file and its .sum alone, recorded in hatch.pin, or else the hatch on PATH; --tool names another modfile, and with a cmd/hatch is a refusal),
which the hooks run, so no branch's own hooks run. A library's pre-push shim, one of them, runs the hatch that the checkout's own
tools/hatch.mod pins (a branch's pin, when the work tree is that branch's), and refuses the push when tools/hatch.mod or
tools/hatch.sum is not origin/main's, unless it is an upgrade of the pinned hatch to a newer plain release whose checksums
the public checksum database gives (HATCH_ALLOW_HOOKS=1 passes a pin that is no verified upgrade). arm sets core.hooksPath there in the
clone's own config, so the clone and its worktrees run those hooks. It
never reads the work tree, so checking out, merging or rebasing a branch
runs none of that branch's hooks. Run it again after main moves. Before a
first push, to an origin that holds no ref, arm --from the commit to push:
armed then judges the clone against it, and pre-push pushes it alone. armed
proves it: core.hooksPath is that folder alone, and the folder holds the
ref's hooks, byte for byte and mode for mode, pre-push among them,
committed as a program (mode 100755). Both run from the top of the work
tree and refuse:

- a GIT_DIR, GIT_WORK_TREE, GIT_COMMON_DIR or GIT_CONFIG* variable, any
  of which could point git at another repository or another config, but
  GIT_CONFIG_NOSYSTEM, and GIT_CONFIG_GLOBAL as below
- a GIT_CONFIG_GLOBAL other than the null device that names no absolute
  path to a readable file outside every git work tree (this one, a sibling
  worktree, another clone; as spelled and as a link leads), or a file there
  that sets a hook.<name>.command or .event, an include.path or an
  includeIf.*.path; the file is read when arm or armed runs, not at a later
  push, and the home's own git config is not read
- a folder that is not the top of its work tree
- a ref that names no commit, or a hooks folder there that holds a link,
  a folder or a submodule
- an installed folder that is a link or holds anything but files
- an include.path or includeIf.*.path in the clone's own config or the
  worktree's, as an included file could set core.hooksPath unseen, and a
  hook.<name>.command or .event there, which git 2.54 and later run beside
  the install

arm chooses which hook files git runs, not what they read: it holds only
while the ref commits no hook git runs at a checkout, merge or rebase
(post-checkout, post-merge, pre-merge-commit, prepare-commit-msg,
commit-msg, post-rewrite, reference-transaction), as such a hook may run
the work tree's code.

arm replaces a core.hooksPath of the tracked folder (--hooks) or of its
own install, and no other value: a person looks at it first. --hooks is
the folder from the top of the tree: relative, clean, with / and no ..
(default hooks). --from is the ref (default refs/remotes/origin/main).

--worktree-hatch, off by default, names the hatch a worktree's own task runs, from the top of the
worktree (.tools/bin/hatch say; where programs end in .exe, that file first). It needs a pre-push that starts the installed hatch (exec "$d/hatch" hook pre-push, where d is the
hook's own folder), not go tool or the library shim: with it on, any other hatch refuses the push.
arm refuses the flag for an installed hatch from before v0.23.0. With it on, the armed
pre-push reads that program's build info, without running it, before any task, and refuses the push
unless it is github.com/birdtable/hatch at a release no older than the hatch that checks the push; a
local build names no version and is refused. The installed hatch must name one, so arm refuses the
flag where it would not, as in a clone whose hatch is built from its own commit.
--worktree-hatch-remedy is what the refusal says to do. arm records both in the install, where no branch writes, and a later arm without
--worktree-hatch keeps them; --worktree-hatch "" turns the check off. Build info is what a file says
of itself: this stops a worktree that fell behind, not a person who means to get round it.

Exit codes for arm and armed:
  0  armed
  1  armed only: the clone is not armed, and why
  2  a usage error; a refusal
  3  git not found on PATH
`

// globalVar names the global config git reads in place of the home's, and
// noSystemVar turns the system's off. A credential environment sets both, and
// arm's own git takes neither from the environment: checkGlobal judges the
// file the first names.
const (
	globalVar   = "GIT_CONFIG_GLOBAL"
	noSystemVar = "GIT_CONFIG_NOSYSTEM"
)

// redirects are the variables that could point git at another repository or
// another config: arm and armed refuse to run beside them, matched in any
// case, and beside any other GIT_CONFIG* but globalVar and noSystemVar.
var redirects = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"}

// say writes one line of the answer, and is exit 2 when the writer cannot take it.
func say(w io.Writer, format string, v ...any) int {
	if _, err := fmt.Fprintf(w, format, v...); err != nil {
		return exitRefused
	}
	return exitDone
}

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
		if strings.HasPrefix(up, "GIT_CONFIG") && up != globalVar && up != noSystemVar {
			return name
		}
	}
	return ""
}

// checkGlobal is an error when a globalVar of the environment, matched in any
// case, names anything but the null device or an absolute path to a readable
// file outside every git work tree, where no checkout writes it, or a file
// there that sets a hook or an include key (go-gitrun's HookKeys).
func (a *arming) checkGlobal(ctx context.Context) error {
	for _, kv := range a.environ {
		name, path, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(name, globalVar) || path == "/dev/null" || path == os.DevNull {
			continue
		}
		err := a.globalFile(ctx, path)
		if err == nil {
			err = a.globalKeys(ctx, path)
		}
		if err != nil {
			return fmt.Errorf("%s names %q, which %w: unset it, or name a file outside every git work tree that git can read and that sets no hook and includes no file", name, path, err)
		}
	}
	return nil
}

// globalFile is why path is not a global config arm and armed run beside, or
// nil.
func (a *arming) globalFile(ctx context.Context, path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("is not an absolute path")
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot be read (%v)", err)
	}
	if !fi.Mode().IsRegular() {
		return errors.New("is not a file")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("cannot be read (%v)", err)
	}
	// Both spellings: a link in the tree, and a link into it.
	for _, p := range []string{path, resolved} {
		in, err := within(a.top, p)
		if err != nil {
			return fmt.Errorf("cannot be read (%v)", err)
		}
		if in {
			return errors.New("is in the work tree, so a branch could write it")
		}
		// Any other work tree too: a sibling worktree or another clone has a
		// checkout that can rewrite the file as well.
		top, err := a.workTreeOf(ctx, filepath.Dir(p))
		if err != nil {
			return fmt.Errorf("cannot be read (%v)", err)
		}
		if top != "" {
			return fmt.Errorf("is in a git work tree (%s), so a checkout there could write it", top)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("cannot be read (%v)", err)
	}
	return f.Close()
}

// workTreeOf is the top of the git work tree dir is in, or "" when it is in
// none: git's rev-parse --show-toplevel from dir, in a bare environment,
// which is 128 for a folder in no work tree, a bare repository's included.
func (a *arming) workTreeOf(ctx context.Context, dir string) (string, error) {
	out, err := a.git.Read(ctx, dir, []string{"rev-parse", "--show-toplevel"}, gitrun.Expr)
	if err == nil {
		return strings.TrimSpace(out), nil
	}
	ex, exited := errors.AsType[*gg.Exited](err)
	switch {
	case !exited:
		return "", err
	case ex.Code == 128:
		// Every fatal error of git is 128, a folder under a .git it cannot
		// read or refuses to trust as well as one in no work tree: only a
		// folder with no .git above it is in none.
		return dotGitAbove(dir)
	default:
		return "", fmt.Errorf("git rev-parse exited %d: %s", ex.Code, strings.TrimSpace(string(ex.Stderr)))
	}
}

// dotGitAbove is the first folder, dir itself or one above it, that holds a
// .git (a folder or a file), or "" for none: a look at the file system that
// needs no git, so a refusal does not rest on git being able to read it.
func dotGitAbove(dir string) (string, error) {
	for ; ; dir = filepath.Dir(dir) {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		switch {
		case err == nil:
			return dir, nil
		case !errors.Is(err, fs.ErrNotExist):
			return "", err
		}
		if filepath.Dir(dir) == dir {
			return "", nil
		}
	}
}

// globalKeys is why the settings of the file at path, read by itself with no
// include followed, are not ones arm and armed run beside, or nil.
func (a *arming) globalKeys(ctx context.Context, path string) error {
	keys, err := a.git.R.HookKeys(ctx, path)
	if err != nil {
		return fmt.Errorf("git cannot read as a config: %w", err)
	}
	if len(keys) > 0 {
		return fmt.Errorf("sets %s", keys[0])
	}
	return nil
}

// within is whether a folder above path is top, by the file system's own
// identity.
func within(top, path string) (bool, error) {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		same, err := sameFolder(top, dir)
		if err != nil || same {
			return same, err
		}
		if filepath.Dir(dir) == dir {
			return false, nil
		}
	}
}

// arming is a run of arm or armed: the clone's top, its git, the hooks
// folder, the ref it is read from, where it is installed, and where it writes.
type arming struct {
	name      string
	folder    string
	from      string
	git       gitrun.Git
	top       string
	installed string
	commit    string   // the ref's commit, read once
	tool      string   // --tool: the modfile a pinned hatch is built from
	src       source   // where the install's hatch comes from, read from the commit
	pin       pin      // the pin, for the pinned source
	environ   []string // the caller's environment, which the build's allowlist is cut from
	version   string   // this hatch's version, "" for a local build
	stdout    io.Writer
	stderr    io.Writer
	// worktree is what --worktree-hatch gave arm, nil when it was not given.
	worktree *worktreeHatch
	// remedy is what --worktree-hatch-remedy gave arm.
	remedy string
	// rename is os.Rename when nil; a test sets it to fail the swap.
	rename func(oldpath, newpath string) error
}

// hookFile is one file of a ref's hooks folder: its name, whether it is
// committed as a program, and its bytes.
type hookFile struct {
	name string
	exec bool
	body []byte
}

// runArm runs arm or armed, name, with args after it, in the folder dir.
func runArm(ctx context.Context, name, dir string, environ, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("hook "+name, flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	folder := fl.String("hooks", "hooks", "")
	from := fl.String("from", defaultFrom, "")
	tool := fl.String("tool", "", "")
	worktree := fl.String("worktree-hatch", "", "")
	remedy := fl.String("worktree-hatch-remedy", "", "")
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
	if *from == "" || strings.HasPrefix(*from, "-") {
		return usageErr(errors.New("--from is a ref, refs/remotes/origin/main say"))
	}
	if *tool != "" && (!local(*tool) || !strings.HasSuffix(*tool, ".mod") || *tool == ".mod") {
		return usageErr(errors.New("--tool is a modfile from the top of the tree: relative, clean, with / and no .., ending in .mod"))
	}
	given := map[string]bool{}
	fl.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if name != "arm" && (given["worktree-hatch"] || given["worktree-hatch-remedy"]) {
		return usageErr(errors.New("--worktree-hatch and --worktree-hatch-remedy are arm's: armed prints what arm recorded"))
	}
	var setting worktreeHatch
	var err error
	switch {
	case given["worktree-hatch"]:
		setting, err = newWorktreeHatch(*worktree, *remedy)
	case strings.ContainsFunc(*remedy, unicode.IsControl):
		err = errors.New("--worktree-hatch-remedy is one line")
	}
	if err != nil {
		return usageErr(err)
	}
	a := &arming{name: name, folder: *folder, from: *from, tool: *tool, environ: environ, stdout: stdout, stderr: stderr, version: selfVersion()}
	if given["worktree-hatch"] {
		a.worktree = &setting
	}
	a.remedy = *remedy
	if v := redirected(environ); v != "" {
		return a.refuse("%s is set: it could point git at another repository or another config, so what %s reads or writes is not this clone's: unset it", v, name)
	}
	g, err := gitrun.Open(readTimeout, readMaxBytes)
	if err != nil {
		fmt.Fprintf(stderr, "hatch hook %s: %v\n", name, err)
		if errors.Is(err, gitrun.ErrNoGit) {
			return exitNoGit
		}
		return exitRefused
	}
	a.git = g
	if a.top, err = a.git.Top(ctx, dir); err != nil {
		return a.refuse("no work tree here: %v", err)
	}
	if same, err := sameFolder(a.top, dir); err != nil {
		return a.refuse("%v", err)
	} else if !same {
		return a.refuse("git's top level here is %s, not this folder: run it from the top of the clone's work tree", a.top)
	}
	if err := a.checkGlobal(ctx); err != nil {
		return a.refuse("%v", err)
	}
	common, err := a.git.Read(ctx, a.top, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, gitrun.Expr)
	if err != nil {
		return a.refuse("git cannot name the clone's git dir: %v", err)
	}
	a.installed = filepath.Join(filepath.FromSlash(strings.TrimSpace(common)), installName)
	if name == "armed" && a.from == defaultFrom {
		// Before a first push there is no origin/main: the clone is judged
		// against the commit it was armed from.
		first, err := armedForFirstPush(ctx, a.git, a.top, a.installed)
		if err != nil {
			return a.refuse("%v", err)
		}
		if first != "" {
			a.from = first
		}
	}
	files, err := a.read(ctx)
	if err != nil {
		return a.refuse("%v", err)
	}
	if err := a.choose(ctx); err != nil {
		return a.refuse("%v", err)
	}
	values, err := a.hooksPath(ctx)
	if err != nil {
		return a.refuse("%v", err)
	}
	if name == "arm" {
		return a.arm(ctx, values, files)
	}
	return a.armed(values, files)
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

// read is each file of the hooks folder in the ref's commit, from git's
// objects and never the work tree. A ref that names no commit, a folder it
// lacks, an entry that is a link, a folder or a submodule, and a hooks folder
// without pre-push are each an error.
func (a *arming) read(ctx context.Context) ([]hookFile, error) {
	commit, err := a.git.Commit(ctx, a.top, a.from)
	if err != nil || commit == "" {
		return nil, fmt.Errorf("%s names no commit here: fetch it first", a.from)
	}
	a.commit = commit
	listing, err := a.git.Tree(ctx, a.top, commit+":"+a.folder, "", false)
	if ex, exited := errors.AsType[*gg.Exited](err); exited {
		return nil, fmt.Errorf("%s has no folder %s: %s", a.from, a.folder, strings.TrimSpace(string(ex.Stderr)))
	} else if err != nil {
		return nil, err
	}
	var files []hookFile
	found := false
	for _, entry := range strings.Split(strings.TrimRight(listing, "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		meta, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("git ls-tree gave %q", entry)
		}
		rel := a.folder + "/" + name
		if !local(name) || strings.ContainsAny(name, `/:`) {
			return nil, fmt.Errorf("%s of %s is not a name a folder can hold", rel, a.from)
		}
		if reserved(name) {
			return nil, fmt.Errorf("%s of %s is a name the install keeps for the armed hatch", rel, a.from)
		}
		mode, oid := fields[0], fields[2]
		if mode != "100644" && mode != "100755" {
			return nil, fmt.Errorf("%s of %s is committed with mode %s: a link, a folder or a submodule, and arm installs files alone", rel, a.from, mode)
		}
		blob, err := a.git.Blob(ctx, a.top, oid)
		if ex, exited := errors.AsType[*gg.Exited](err); exited {
			return nil, fmt.Errorf("git cat-file of %s exited %d: %s", rel, ex.Code, strings.TrimSpace(string(ex.Stderr)))
		} else if err != nil {
			return nil, err
		}
		files = append(files, hookFile{name: name, exec: mode == "100755", body: []byte(blob)})
		if name == armedHook {
			found = true
			if mode != "100755" {
				return nil, fmt.Errorf("%s of %s is committed with mode %s, not 100755, so git would not run it", rel, a.from, mode)
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("%s/%s is not committed in %s, so there is no hook to install", a.folder, armedHook, a.from)
	}
	return files, nil
}

// hooksPath is core.hooksPath as this clone's own config holds it: each
// value of the local config, then each of the worktree's, which git reads
// last when extensions.worktreeConfig is on, and is the local one when not.
// hatch's git reads set core.hooksPath on the command line, and neither scope
// reads it, nor any config of the host's.
func (a *arming) hooksPath(ctx context.Context) ([]string, error) {
	if err := a.noHookKeys(ctx, gg.ScopeLocal, "the clone's own config"); err != nil {
		return nil, err
	}
	all, err := a.values(ctx, gg.ScopeLocal, gg.HooksPathKey)
	if err != nil {
		return nil, err
	}
	on, err := a.values(ctx, gg.ScopeLocal, gg.WorktreeConfigKey)
	if err != nil {
		return nil, err
	}
	if len(on) > 0 && on[len(on)-1] == "true" {
		if err := a.noHookKeys(ctx, gg.ScopeWorktree, "this worktree's own config"); err != nil {
			return nil, err
		}
		wt, err := a.values(ctx, gg.ScopeWorktree, gg.HooksPathKey)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(wt, func(v string) bool { return !a.isInstalled(v) }) {
			// arm writes the clone's config alone, and git reads this one
			// after it: a value here is never arm's to replace.
			return nil, fmt.Errorf("core.hooksPath is %q in this worktree's own config, which git reads last: a person looks at it first", wt)
		}
		all = append(all, wt...)
	}
	return all, nil
}

// noHookKeys is an error when the config of scope includes another file or
// sets a hook, the keys go-gitrun's ScopeHookKeys answers. git reads an included file where the
// include stands, and git config with a scope leaves it out, so a
// core.hooksPath set there, by a file a branch commits or for one branch
// alone (onbranch:), would run in place of the install with armed none the
// wiser; and git 2.54 and later run a hook.<name>.command of any config
// beside the hooks folder: a person looks at it first.
func (a *arming) noHookKeys(ctx context.Context, scope gg.Scope, what string) error {
	names, err := a.git.R.ScopeHookKeys(ctx, a.top, scope)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	var includes, hooks []string
	for _, name := range names {
		if strings.HasPrefix(name, "hook.") {
			hooks = append(hooks, name)
		} else {
			includes = append(includes, name)
		}
	}
	var why []string
	if len(includes) > 0 {
		why = append(why, fmt.Sprintf("includes another file (%s), which can set core.hooksPath where arm and armed cannot see it", strings.Join(includes, ", ")))
	}
	if len(hooks) > 0 {
		why = append(why, fmt.Sprintf("sets %s, which git 2.54 and later run beside the hooks folder", strings.Join(hooks, ", ")))
	}
	return fmt.Errorf("%s %s: a person looks at it first", what, strings.Join(why, ", and "))
}

// values is each value of the config key in the scope's file alone: none
// when the key is unset.
func (a *arming) values(ctx context.Context, scope gg.Scope, key gg.ScopeKey) ([]string, error) {
	return a.git.R.ScopeValues(ctx, a.top, scope, key)
}

// isInstalled is whether the core.hooksPath value v names the install folder.
func (a *arming) isInstalled(v string) bool {
	return filepath.IsAbs(filepath.FromSlash(v)) && filepath.Clean(filepath.FromSlash(v)) == filepath.Clean(a.installed)
}

// arm installs files and points core.hooksPath at them, in the clone's
// config, which its worktrees share. A value that is neither the tracked
// folder nor the install is a refusal, and nothing is written.
func (a *arming) arm(ctx context.Context, values []string, files []hookFile) int {
	if v := a.newerInstall(); v != "" {
		return a.refuse("armed by hatch %s, this is %s: arm with that hatch or a newer one, or the two would write over each other", v, a.version)
	}
	for _, v := range values {
		if v != a.folder && !a.isInstalled(v) {
			return a.refuse("core.hooksPath is already %q, not %s or %s: arm replaces those alone and never another value; a person looks at it first", v, a.folder, filepath.ToSlash(a.installed))
		}
	}
	built, err := a.buildFiles(ctx)
	if err != nil {
		return a.refuse("the hatch of %s cannot be built, so nothing is installed: %v", a.from, err)
	}
	// Read after the build, which can take minutes, so another arm's setting is not put back over.
	setting, err := a.setting()
	if err != nil {
		return a.refuse("%v", err)
	}
	if setting.path != "" {
		if isShim(files) {
			return a.refuse("%s's pre-push is the library shim, which runs the checkout's own pin, so no worktree hatch can be held to another, and nothing is installed (--worktree-hatch \"\" turns the setting off)", a.from)
		}
		if why := tooOld(builtVersion(built)); why != "" {
			return a.refuse("the hatch of %s %s, so it cannot hold a worktree's hatch to anything, and nothing is installed: --worktree-hatch needs a pinned release from %s on", a.from, why, worktreeSince)
		}
	}
	built = append(built, hookFile{name: fromName, body: []byte(a.commit + "\n")})
	if a.version != "" {
		built = append(built, hookFile{name: versionName, body: []byte(a.version + "\n")})
	}
	if setting.path != "" {
		built = append(built, setting.file())
	}
	if err := a.install(append(files, built...)); err != nil {
		return a.refuse("%v", err)
	}
	if len(values) != 1 || !a.isInstalled(values[0]) {
		if err := a.git.R.SetHooksPath(ctx, a.top, a.installed); err != nil {
			return a.refuse("%v", err)
		}
	}
	return say(a.stdout, "hatch hook arm: armed: %s/ of %s installed in %s, which this clone and its worktrees run; no branch's own hooks run, though a library's pre-push shim runs the hatch the checkout's tools/hatch.mod pins and refuses one that is not origin/main's unless it upgrades hatch to a newer release the public checksum database vouches for (hatch hook armed proves it)\n", a.folder, a.from, filepath.ToSlash(a.installed))
}

// setting is the worktree hatch setting this arm records: what --worktree-hatch gave, or the one the install holds,
// which a hook that arms again by itself keeps.
func (a *arming) setting() (worktreeHatch, error) {
	if a.worktree != nil {
		return *a.worktree, nil
	}
	setting, err := readWorktreeHatch(a.installed)
	if err != nil || a.remedy == "" {
		return setting, err
	}
	if setting.path == "" {
		return setting, errors.New("--worktree-hatch-remedy goes with --worktree-hatch <path>, and none is recorded")
	}
	setting.remedy = a.remedy
	return setting, nil
}

// install writes files into a fresh folder beside the install and swaps it
// in whole, so a hook the ref no longer holds goes, and a failed install
// leaves the last one as it was.
func (a *arming) install(files []hookFile) error {
	parent := filepath.Dir(a.installed)
	if err := a.folderOrNone(); err != nil {
		return err
	}
	fresh, err := os.MkdirTemp(parent, installName+".new-")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(fresh)
		}
	}()
	for _, f := range files {
		perm := os.FileMode(0o644)
		if f.exec {
			perm = 0o755
		}
		p := filepath.Join(fresh, f.name)
		w, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if err != nil {
			return err
		}
		_, werr := w.Write(f.body)
		if cerr := w.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return werr
		}
		// The umask may have taken a bit the mode asks for.
		if err := os.Chmod(p, perm); err != nil {
			return err
		}
	}
	if err := os.Chmod(fresh, 0o755); err != nil {
		return err
	}
	rename := a.rename
	if rename == nil {
		rename = os.Rename
	}
	old := ""
	if _, err := os.Lstat(a.installed); err == nil {
		if old, err = os.MkdirTemp(parent, installName+".old-"); err != nil {
			return err
		}
		if err := rename(a.installed, filepath.Join(old, installName)); err != nil {
			_ = os.Remove(old)
			return err
		}
	}
	if err := rename(fresh, a.installed); err != nil {
		if old == "" {
			return err
		}
		// The last install goes back where git looks for it: core.hooksPath
		// names it, and without it git would run no hook at all.
		if rerr := rename(filepath.Join(old, installName), a.installed); rerr != nil {
			return fmt.Errorf("%v; the last install is kept at %s, and putting it back failed: %v", err, filepath.ToSlash(filepath.Join(old, installName)), rerr)
		}
		_ = os.Remove(old)
		return err
	}
	keep = true
	if old != "" {
		_ = os.RemoveAll(old)
	}
	return nil
}

// folderOrNone is nil when the install is a folder of files, or absent; a
// link, or a folder that holds anything but files, is an error: a person looks
// at it first.
func (a *arming) folderOrNone() error {
	fi, err := os.Lstat(a.installed)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is a link or not a folder: a person looks at it first", filepath.ToSlash(a.installed))
	}
	entries, err := os.ReadDir(a.installed)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			return fmt.Errorf("%s/%s is a link or not a regular file: a person looks at it first", filepath.ToSlash(a.installed), e.Name())
		}
	}
	return nil
}

// armed answers whether git runs the ref's hooks here: core.hooksPath is
// the install alone, and the install holds files, exactly.
func (a *arming) armed(values []string, files []hookFile) int {
	no := func(format string, v ...any) int {
		fmt.Fprintf(a.stdout, "hatch hook armed: not armed: "+format+"\n", v...)
		return exitNotArmed
	}
	at := filepath.ToSlash(a.installed)
	switch {
	case len(values) == 0:
		return no("core.hooksPath is unset, so no hook of %s runs in this clone: run hatch hook arm", a.from)
	case len(values) > 1 || !a.isInstalled(values[0]):
		return no("core.hooksPath is %q, not %s alone, so what git runs here is not %s's install, and a branch may change it: run hatch hook arm", values, at, a.from)
	}
	if err := a.folderOrNone(); err != nil {
		return a.refuse("%v", err)
	}
	entries, err := os.ReadDir(a.installed)
	if errors.Is(err, fs.ErrNotExist) {
		return no("%s is not there: run hatch hook arm", at)
	}
	if err != nil {
		return a.refuse("%v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	for _, f := range files {
		if !slices.Contains(names, f.name) {
			return no("%s/%s is not installed, and %s holds it: run hatch hook arm", at, f.name, a.from)
		}
		p := filepath.Join(a.installed, f.name)
		body, err := os.ReadFile(p)
		if err != nil {
			return a.refuse("%v", err)
		}
		if !bytes.Equal(body, f.body) {
			return no("%s/%s is not %s's: run hatch hook arm", at, f.name, a.from)
		}
		if fi, err := os.Lstat(p); err != nil {
			return a.refuse("%v", err)
		} else if runsByMode() && (fi.Mode().Perm()&0o100 != 0) != f.exec {
			return no("%s/%s has mode %v, and %s commits it %s: run hatch hook arm", at, f.name, fi.Mode().Perm(), a.from, map[bool]string{true: "as a program", false: "as a plain file"}[f.exec])
		}
	}
	if msg := a.installedHatch(at); msg != "" {
		return no("%s", msg)
	}
	for _, n := range names {
		if reserved(n) {
			continue
		}
		if !slices.ContainsFunc(files, func(f hookFile) bool { return f.name == n }) {
			if v := a.newerInstall(); v != "" {
				return no("armed by hatch %s, this is %s: %s/%s is a name this hatch does not know, which may be that hatch's own and no hook: arm and armed with that hatch or a newer one", v, a.version, at, n)
			}
			return no("%s/%s is installed, and %s does not hold it: run hatch hook arm", at, n, a.from)
		}
	}
	held, err := readWorktreeHatch(a.installed)
	if err != nil {
		return a.refuse("%v", err)
	}
	if held.path != "" {
		if isShim(files) {
			return no("%s's pre-push is the library shim, which does not look at the worktree hatch setting: hatch hook arm --worktree-hatch \"\" turns it off", a.from)
		}
		bi, err := readBuild(filepath.Join(a.installed, binaryName()))
		if err != nil {
			return no("the installed hatch cannot be read, so the worktree hatch setting is not checked: run hatch hook arm")
		}
		if why := tooOld(bi.Main.Version); why != "" {
			return no("the installed hatch %s, so the worktree hatch setting is not checked: pin a release from %s on and run hatch hook arm", why, worktreeSince)
		}
		say(a.stdout, "hatch hook armed: pre-push, when it is the installed hatch, refuses a worktree whose %s is older than that; it then says: %s\n", held.path, held.remedy)
	}
	return say(a.stdout, "hatch hook armed: armed: %s/ of %s is what this clone runs, from %s; %s; a library's pre-push shim runs the hatch its tools/hatch.mod pins, and refuses a pin or sum that is not origin/main's unless it upgrades hatch to a newer release the public checksum database vouches for\n", a.folder, a.from, at, a.named())
}

// installedHatch is why the install's hatch is not the one the ref gives, or "", by the source: it holds the
// record of that source alone, and no record of another.
func (a *arming) installedHatch(at string) string {
	other := map[source]string{fromRef: pinName, fromPin: shaName, fromPath: shaName}[a.src]
	if _, err := os.Lstat(filepath.Join(a.installed, other)); err == nil {
		return fmt.Sprintf("%s/%s is installed, and the hatch of %s now comes from another source: run hatch hook arm", at, other, a.from)
	}
	switch a.src {
	case fromPin:
		return a.pinnedHatch(at)
	case fromPath:
		return a.pathHatch(at)
	}
	return a.builtHatch(at)
}

// builtHatch is why the install's hatch is not the ref's, or "": the program is not there, or not a program,
// or its recorded commit is not the ref's now. The program's bytes are not compared: a build is not a file the
// ref holds, and the recorded commit is what says what it was built from.
func (a *arming) builtHatch(at string) string {
	recorded, err := os.ReadFile(filepath.Join(a.installed, shaName))
	if err != nil {
		return fmt.Sprintf("%s/%s is not there, so no hatch was built from %s: run hatch hook arm", at, shaName, a.from)
	}
	if got := strings.TrimSpace(string(recorded)); got != a.commit {
		return fmt.Sprintf("%s/%s was built from %s and %s is at %s: run hatch hook arm", at, binaryName(), got, a.from, a.commit)
	}
	fi, err := os.Lstat(filepath.Join(a.installed, binaryName()))
	if err != nil || !fi.Mode().IsRegular() || runsByMode() && fi.Mode().Perm()&0o100 == 0 {
		return fmt.Sprintf("%s/%s is not a program: run hatch hook arm", at, binaryName())
	}
	return ""
}
