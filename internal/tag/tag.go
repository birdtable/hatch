// Package tag holds a tree to what a release built from it must be: the commit its tag names.
//
// Built on: the standard library and internal/gitrun, which runs each git call but the two symbolic-ref reads
// (its legacy.go) through go-gitrun's verbs.
// Adds: the three moments of a release, before the tag, the recipe's dry release (--snapshot) and the
// publish (--tagged), each refusing a tree that is not clean; the remote asked with git ls-remote, the one
// ref that answers for a name (a decoy whose name ends in it does not), and a refusal that names its reason.
// It changes no ref.
// Configured by: the caller: the remote and the branch are its flags, with no default, and the version is the
// word its changelog tool prints; hatch reads no changelog.
package tag

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"

	"github.com/birdtable/hatch/internal/gitrun"
)

const (
	exitOK     = 0
	exitRefuse = 1
	exitUsage  = 2
	exitNoGit  = 3
	gitTimeout = 2 * time.Minute
)

const usage = `usage: hatch tag --remote <name> --branch <name> [--dir <folder>] <version>
       hatch tag --remote <name> --snapshot [--dir <folder>]
       hatch tag --remote <name> --tagged [--on <branch>] [--dir <folder>] <version>

Any of the three takes --prefix <folder> before the version, for a module in a folder of the repository.

--remote    the remote the release is held to; required, and a name, not an option of git's
--branch    the branch a release is tagged on; required before the tag, and not given with the others
--dir       a folder of the repository (default .), made absolute and clean before git is asked
--snapshot  the recipe's dry release: a clean tree at any sha, and a branch the remote holds the same
--tagged    the publish: HEAD is the annotated tag <version>, and the remote's tag is the same commit,
            which is on the remote's default branch, or on the branch --on names
--on        the branch a --tagged commit must be on, when it is not the remote's default branch
--prefix    a folder of the repository (one or more slash-separated module-path elements: lower case, digits,
            - . and _), so the tag is <prefix>/<version>, as Go reads the tag of a module in a folder

Every moment refuses a tree that is not clean: the release builds the commit, so an edit it does not hold
would ship unseen. Before the tag, HEAD is the branch, the remote's branch is the same commit (not behind,
ahead or apart), and <version> is a tag neither here nor on the remote. --snapshot runs at any sha: on a
branch the remote holds, the branch is the remote's. --tagged holds HEAD to the annotated tag <version>, and
the remote's tag to the same commit, and that commit to be an ancestor of the remote's default branch (read
from refs/remotes/<remote>/HEAD, or asked with git ls-remote --symref) or of the remote's --on branch: a tag on a
side branch is refused by name. <version> is a release tag: v, a semantic version, a pre-release
allowed; it is refused before git is asked when it is not. The version is the caller's, as its changelog
tool prints it: hatch reads no changelog.

hatch tag asks the remote with git ls-remote and changes no ref, with the account's own home (its git
configuration and sign-in) and no prompt; a remote that is asked and cannot be read is a refusal.
--snapshot on a detached HEAD asks none, as there is no branch to compare, so it passes there whatever the
remote is. A refusal names its reason on stderr and exits 1; a pass prints one line on stdout.

exit codes of hatch tag:
  0  the tree is what the moment asks
  1  refused, with its reason on stderr
  2  a usage error
  3  git not found on PATH
`

// tagForm is a release tag: v and a semantic version, a pre-release allowed.
var tagForm = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)

type mode int

const (
	before mode = iota
	snapshot
	tagged
)

// request is what the flags and the word asked for.
type request struct {
	mode                                 mode
	dir, remote, branch, tag, prefix, on string
}

// errRefused begins every refusal, so its line says so.
var errRefused = errors.New("refused")

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errRefused, fmt.Sprintf(format, a...))
}

// Run runs hatch tag and returns its exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	req, ok := parse(args)
	if !ok {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if req.mode != snapshot {
		if refusal := req.name(); refusal != nil {
			fmt.Fprintf(stderr, "hatch tag: %v\n", refusal)
			return exitRefuse
		}
	}
	// go-gitrun takes only an absolute, clean root, so --dir, "." by default, is resolved against the
	// working folder before git is asked.
	abs, err := filepath.Abs(req.dir)
	if err != nil {
		fmt.Fprintf(stderr, "hatch tag: %v\n", refuse("--dir cannot be made absolute: %v", gitrun.Bare(err)))
		return exitRefuse
	}
	req.dir = filepath.Clean(abs)
	gr, err := gitrun.OpenLogin(gitTimeout, 1<<20)
	if err != nil {
		fmt.Fprintf(stderr, "hatch tag: %v\n", err)
		if errors.Is(err, gitrun.ErrNoGit) {
			return exitNoGit
		}
		return exitRefuse
	}
	g := &guard{ctx: ctx, git: gr, req: req}
	said, err := g.step()
	if err != nil {
		fmt.Fprintf(stderr, "hatch tag: %v\n", err)
		return exitRefuse
	}
	fmt.Fprintf(stdout, "hatch tag: ok: %s\n", said)
	return exitOK
}

// parse reads the flags and the word. It is false for any form the usage does not give.
func parse(args []string) (request, bool) {
	fl := flag.NewFlagSet("tag", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	dir := fl.String("dir", ".", "")
	remote := fl.String("remote", "", "")
	branch := fl.String("branch", "", "")
	snap := fl.Bool("snapshot", false, "")
	tg := fl.Bool("tagged", false, "")
	prefix := fl.String("prefix", "", "")
	on := fl.String("on", "", "")
	if err := fl.Parse(args); err != nil {
		return request{}, false
	}
	req := request{dir: *dir, remote: *remote, branch: *branch, prefix: *prefix, on: *on}
	words := 1
	switch {
	case *snap && *tg:
		return request{}, false
	case *snap:
		req.mode, words = snapshot, 0
	case *tg:
		req.mode = tagged
	}
	rest := fl.Args()
	// A remote is a word of git's command line: one that starts with a dash would be read as an option of
	// ls-remote, so it is no remote.
	switch {
	case len(rest) != words, req.remote == "", strings.HasPrefix(req.remote, "-"), req.dir == "":
		return request{}, false
	case req.mode == before && req.branch == "", req.mode != before && req.branch != "":
		return request{}, false
	case req.mode == before && (strings.HasPrefix(req.branch, "-") || strings.ContainsAny(req.branch, " \t\r\n:")):
		return request{}, false
	case req.mode == snapshot && req.prefix != "", req.mode != tagged && req.on != "":
		return request{}, false
	case req.on != "" && (strings.HasPrefix(req.on, "-") || strings.ContainsAny(req.on, " \t\r\n:")):
		return request{}, false
	}
	if words == 1 {
		req.tag = rest[0]
	}
	return req, true
}

// prefixElement is one folder name of a prefix: a module-path element, lower case, digits, - . and _.
var prefixElement = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// name checks the version, and with a prefix the prefix, and sets req.tag to the tag's name: the version, or
// <prefix>/<version>. The version may be given with the prefix already on it.
func (r *request) name() error {
	v := r.tag
	if r.prefix != "" {
		for _, e := range strings.Split(r.prefix, "/") {
			if !prefixElement.MatchString(e) || strings.Contains(e, "..") || strings.HasSuffix(e, ".") {
				return refuse("%q is no prefix: it is folder names of lower case, digits, - . and _, joined by /, with no .. and no / at either end", r.prefix)
			}
		}
		v = strings.TrimPrefix(v, r.prefix+"/")
	}
	if !tagForm.MatchString(v) {
		return refuse("no version to release: %q is not a release tag (v, then a semantic version); batch one and commit the changelog", v)
	}
	if r.prefix != "" {
		v = r.prefix + "/" + v
	}
	r.tag = v
	return nil
}

// guard asks git in one repository.
type guard struct {
	ctx    context.Context
	git    gitrun.Git
	req    request
	head   string
	branch string
	// ask answers a read of the remote's refs in place of go-gitrun's, which a test sets to make the remote fail
	// a read: go-gitrun never runs the repository's own uploadpack, so a stand-in remote cannot.
	ask func(ctx context.Context, dir, remote string, q gg.RefQuery) ([]gg.RemoteRef, error)
}

// remoteRefs asks the remote for the refs q names.
func (g *guard) remoteRefs(q gg.RefQuery) ([]gg.RemoteRef, error) {
	if g.ask != nil {
		return g.ask(g.ctx, g.req.dir, g.req.remote, q)
	}
	return g.git.R.RemoteRefs(g.ctx, g.req.dir, g.req.remote, q)
}

// line is the first line git printed for args, when it ran and exited 0. It is the call go-gitrun has no verb
// for (symbolic-ref), so it runs on the minimal runner of internal/gitrun's legacy.go.
func (g *guard) line(args ...string) (string, bool) {
	res, err := g.git.Run(g.ctx, g.req.dir, args...)
	if err != nil || res.Code != 0 {
		return "", false
	}
	return strings.TrimSpace(string(res.Stdout)), true
}

func (g *guard) step() (string, error) {
	status, err := g.git.R.Status(g.ctx, g.req.dir)
	if err != nil {
		return "", fmt.Errorf("%w: git status failed: %w", errRefused, err)
	}
	if n := status.Staged + status.Changed + status.Untracked + status.Unmerged; n > 0 {
		return "", refuse("the tree is not clean, %d paths: commit or remove what git status lists, so the release is the commit", n)
	}
	head, err := g.git.Commit(g.ctx, g.req.dir, "HEAD")
	if err != nil {
		return "", refuse("HEAD names no commit")
	}
	g.head = head
	g.branch, _ = g.line("symbolic-ref", "-q", "--short", "HEAD")
	switch g.req.mode {
	case snapshot:
		return g.snapshot()
	case before:
		return g.before()
	}
	return g.tagged()
}

func (g *guard) snapshot() (string, error) {
	if g.branch != "" {
		tip, ok, err := g.onRemote("refs/heads/" + g.branch)
		if err != nil {
			return "", refuse("%s could not be read, so the branch was not compared", g.req.remote)
		}
		if ok {
			if err := g.sameAsRemote(tip); err != nil {
				return "", err
			}
			return fmt.Sprintf("%s at %s, clean, and %s's %s", g.branch, g.head, g.req.remote, g.branch), nil
		}
	}
	name := g.branch
	if name == "" {
		name = "a detached HEAD"
	}
	return fmt.Sprintf("%s at %s, clean; %s holds no such branch, so none was compared", name, g.head, g.req.remote), nil
}

func (g *guard) before() (string, error) {
	v, main := g.req.tag, g.req.branch
	if g.branch != main {
		name := g.branch
		if name == "" {
			name = "detached"
		}
		return "", refuse("HEAD is %s, not %s: a release is tagged on %s", name, main, main)
	}
	tip, ok, err := g.onRemote("refs/heads/" + main)
	if err != nil || !ok {
		return "", refuse("%s has no %s, or it could not be read", g.req.remote, main)
	}
	if err := g.sameAsRemote(tip); err != nil {
		return "", err
	}
	if g.git.Names(g.ctx, g.req.dir, "refs/tags/"+v) {
		return "", refuse("the tag %s exists here: it was released, so batch the next version", v)
	}
	// RemoteRefs answers no ref for a tag the remote lacks, and an error for a remote it could not read.
	refs, err := g.remoteRefs(gg.TagRef(v))
	switch {
	case err != nil:
		return "", refuse("%s's tags could not be read", g.req.remote)
	case len(refs) > 0:
		return "", refuse("the tag %s exists on %s: it was released, so batch the next version", v, g.req.remote)
	}
	return fmt.Sprintf("%s at %s, clean, and %s's %s; %s is not a tag yet", main, g.head, g.req.remote, main, v), nil
}

func (g *guard) tagged() (string, error) {
	v := g.req.tag
	if kind, err := g.git.Kind(g.ctx, g.req.dir, "refs/tags/"+v); err != nil || kind != "tag" {
		return "", refuse("%s is no annotated tag here: a release is published from the tag a person made with git tag -a", v)
	}
	if at, err := g.git.Commit(g.ctx, g.req.dir, "refs/tags/"+v); err != nil || at != g.head {
		return "", refuse("%s is not HEAD: check out the tag, then publish", v)
	}
	there, ok, err := g.onRemote("refs/tags/" + v + "^{}")
	if err != nil || !ok {
		return "", refuse("%s has no tag %s: push the tag, then publish", g.req.remote, v)
	}
	if there != g.head {
		return "", refuse("%s's %s is %s, not HEAD %s", g.req.remote, v, there, g.head)
	}
	branch, err := g.onBranch(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s at %s, annotated, clean, the same on %s and on %s's %s", v, g.head, g.req.remote, g.req.remote, branch), nil
}

// onBranch is the branch the tagged commit is an ancestor of, the --on branch or the remote's default one, as the
// remote holds it now; a commit that is on neither is refused by the branch's name.
func (g *guard) onBranch(v string) (string, error) {
	name := g.req.on
	if name == "" {
		var ok bool
		if name, ok = g.defaultBranch(); !ok {
			return "", refuse("%s's default branch could not be read, so %s was not held to it: name the branch with --on", g.req.remote, v)
		}
	}
	tip, ok, err := g.onRemote("refs/heads/" + name)
	if err != nil || !ok {
		return "", refuse("%s has no branch %s, or it could not be read", g.req.remote, name)
	}
	if !g.git.Has(g.ctx, g.req.dir, tip+"^{commit}") {
		return "", refuse("%s's %s is %s, which is not here: fetch, then publish", g.req.remote, name, tip)
	}
	if !g.git.Ancestor(g.ctx, g.req.dir, g.head, tip) {
		return "", refuse("%s is %s, which is not on %s's %s (%s): a release is tagged on the branch", v, g.head, g.req.remote, name, tip)
	}
	return name, nil
}

// defaultBranch is the name of the remote's default branch: refs/remotes/<remote>/HEAD, or what git ls-remote
// --symref says HEAD points at.
func (g *guard) defaultBranch() (string, bool) {
	if ref, ok := g.line("symbolic-ref", "-q", "refs/remotes/"+g.req.remote+"/HEAD"); ok {
		if name, found := strings.CutPrefix(ref, "refs/remotes/"+g.req.remote+"/"); found && name != "" {
			return name, true
		}
	}
	refs, err := g.remoteRefs(gg.HeadSymref())
	if err != nil {
		return "", false
	}
	for _, r := range refs {
		if r.Name != "HEAD" {
			continue
		}
		if name, ok := strings.CutPrefix(r.Symref, "refs/heads/"); ok && name != "" {
			return name, true
		}
	}
	return "", false
}

// onRemote answers the commit the remote's ref names, and false when it has none. A remote that could not be
// read is an error. Only the ref whose name is ref itself, and exactly one, answers: a branch is asked for by
// its name alone (Ref), and a tag's peeled commit, refs/tags/<name>^{}, is read among every ref the remote
// advertises, as Ref takes no peeled name.
func (g *guard) onRemote(ref string) (string, bool, error) {
	q := gg.AllRefs()
	if !strings.HasSuffix(ref, "^{}") {
		q = gg.Ref(ref)
	}
	refs, err := g.remoteRefs(q)
	if err != nil {
		return "", false, err
	}
	var found []string
	for _, r := range refs {
		if r.Name == ref {
			found = append(found, r.OID)
		}
	}
	if len(found) != 1 || found[0] == "" {
		return "", false, nil
	}
	return found[0], true, nil
}

// sameAsRemote refuses a branch that is behind, ahead of, or apart from its remote's: the release is tagged on
// the commit the remote holds.
func (g *guard) sameAsRemote(tip string) error {
	if tip == g.head {
		return nil
	}
	b, r := g.branch, g.req.remote
	if g.git.Has(g.ctx, g.req.dir, tip+"^{commit}") && g.git.Ancestor(g.ctx, g.req.dir, g.head, tip) {
		return refuse("%s is behind %s's %s: HEAD is %s and %s has %s; pull, then run the release again", b, r, b, g.head, r, tip)
	}
	if g.git.Ancestor(g.ctx, g.req.dir, tip, g.head) {
		return refuse("%s is ahead of %s's %s: HEAD is %s and %s has %s; land it first", b, r, b, g.head, r, tip)
	}
	return refuse("%s is not %s's %s: HEAD is %s and %s has %s; fetch and pull", b, r, b, g.head, r, tip)
}
