package gitrun

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"
)

// MaxListing is the most bytes a verb run through Git.R may print: go-gitrun's
// own cap for a verb that prints a tree or a file.
const MaxListing = 4 << 20

// Expr is the kind of a revision expression or a range the caller got from git
// or from a hook's input, such as <sha>^{commit} or <base>..HEAD: printable
// ASCII with no space. go-gitrun's Rev refuses ^ and .., which these hold; this
// kind takes them, and no slot takes a value that starts with -.
var Expr = gg.NewKind("revision expression", func(s string) error {
	for i := range len(s) {
		if c := s[i]; c <= ' ' || c >= 0x7f {
			return errors.New("not printable ASCII without a space")
		}
	}
	return nil
}, nil)

// Spec is the kind of one pathspec or one glob of the caller's, which git reads
// as written: any text with no control character.
var Spec = gg.NewKind("pathspec", func(s string) error {
	if strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return errors.New("holds a control character")
	}
	return nil
}, nil)

// Word is the fixed arguments of a verb.
func Word(ss ...string) []gg.Arg {
	out := make([]gg.Arg, len(ss))
	for i, s := range ss {
		out[i] = gg.Word(s)
	}
	return out
}

// Args joins the arguments of a verb.
func Args(parts ...[]gg.Arg) []gg.Arg {
	var out []gg.Arg
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// Values makes a value of k for each of ss.
func Values(k gg.Kind, ss ...string) ([]gg.Value, error) {
	out := make([]gg.Value, len(ss))
	for i, s := range ss {
		v, err := k.Value(s)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// Do runs the verb v in dir, with vals in its slots, through go-gitrun, and
// returns what it printed. dir may be relative: it is made absolute. A git
// that exits non-zero is a *gg.Exited, which Code reads.
func (g Git) Do(ctx context.Context, dir string, v gg.Verb, vals ...gg.Value) (string, error) {
	if g.R == nil {
		return "", errors.New("the Git has no go-gitrun: make it with Open")
	}
	abs, err := filepath.Abs(g.at(dir))
	if err != nil {
		return "", Bare(err)
	}
	if v.Max == 0 {
		v.Max = MaxListing
	}
	// A bare git directory of hatch's own is read only where GIT_DIR names it.
	v.Bare = v.Bare || g.Over != ""
	out, err := g.R.Run(ctx, abs, v, gg.Input{}, vals...)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// Code is the exit code of a git that ran and exited, from an error Do gave.
func Code(err error) (int, bool) {
	if ex, ok := errors.AsType[*gg.Exited](err); ok {
		return ex.Code, true
	}
	return 0, false
}

// Silent is whether err is a git that exited 1 and printed nothing on stderr,
// as rev-parse --quiet does for a name that names nothing.
func Silent(err error) bool {
	ex, ok := errors.AsType[*gg.Exited](err)
	return ok && ex.Code == 1 && len(ex.Stderr) == 0
}

var (
	verbTop = gg.Verb{Name: "work-tree-top", Args: Word("rev-parse", "--show-toplevel"), Max: 4096}
	// The grafts file is looked for under the git folder, not asked of git with
	// --git-path info/grafts: go-gitrun sets GIT_GRAFT_FILE to the null device,
	// which git answers there, and the null device always exists.
	verbGrafts  = gg.Verb{Name: "git-common-dir", Args: Word("rev-parse", "--git-common-dir"), Max: 4096}
	verbShallow = gg.Verb{Name: "is-shallow", Args: Word("rev-parse", "--is-shallow-repository"), Max: 64}
)

// Top is the root of the work tree dir lies in, absolute. A folder that is
// in no work tree is an error.
func (g Git) Top(ctx context.Context, dir string) (string, error) {
	out, err := g.Do(ctx, dir, verbTop)
	if err != nil {
		return "", err
	}
	top := strings.TrimRight(out, "\r\n")
	if top == "" {
		return "", errors.New("git rev-parse printed no work tree")
	}
	return filepath.Abs(filepath.FromSlash(top))
}

// Cut is a finding for each way the repository in dir shows git a history cut
// short or rejoined, which a scan of it cannot read whole: a grafts file, which
// gives a commit other parents than it has, and a shallow clone, whose git shows
// its oldest commits without their parents. hatch names and hatch secrets
// refuse each in these words.
func (g Git) Cut(ctx context.Context, dir string) ([]string, error) {
	var found []string
	grafts, err := g.Do(ctx, dir, verbGrafts)
	if err != nil {
		return nil, err
	}
	gitDir := filepath.FromSlash(strings.TrimRight(grafts, "\r\n"))
	if gitDir == "" {
		return nil, errors.New("git rev-parse printed no git folder")
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	file := filepath.Join(gitDir, "info", "grafts")
	switch _, err := os.Lstat(file); {
	case err == nil:
		found = append(found, "info/grafts in the git folder: git gives a commit other parents than it has, and the scan refuses it: delete the file")
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("the git folder's info/grafts cannot be looked for: %w", Bare(err))
	}
	shallow, err := g.Do(ctx, dir, verbShallow)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(shallow) != "false" {
		found = append(found, "the clone is shallow: git shows its oldest commits without their parents, and the scan refuses it: run git fetch --unshallow")
	}
	return found, nil
}

var verbTracked = gg.Verb{Name: "tracked-paths", Args: Word("ls-files", "-z"), Max: MaxListing}

// Paths is the path of every file git tracks under root, relative to it, with
// / between the parts, in git's order. Unlike go-gitrun's Entries it checks no
// path: hatch names judges each name the repository holds, whatever it holds.
func (g Git) Paths(ctx context.Context, root string) ([]string, error) {
	out, err := g.Do(ctx, root, verbTracked)
	if err != nil {
		return nil, err
	}
	var paths []string
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// ErrNoCommit is what Commit answers for a name that names no commit.
var ErrNoCommit = errors.New("names no commit")

// Read runs the fixed words of a verb in dir with each of vals after them, as
// the one kind k, and returns what it printed. The words end in --end-of-options
// or in a -- where a value could be read as an option or a path.
func (g Git) Read(ctx context.Context, dir string, fixed []string, k gg.Kind, vals ...string) (string, error) {
	vs, err := Values(k, vals...)
	if err != nil {
		return "", err
	}
	// A verb's name is 1 to 64 bytes of a-z, 0-9 and -: the git subcommand, never a flag.
	v := gg.Verb{Name: fixed[0], Args: Word(fixed...)}
	for range vals {
		v.Args = append(v.Args, gg.Slot(k))
	}
	return g.Do(ctx, dir, v, vs...)
}

// Commit is the id of the commit expr names in dir. A name that names none is
// ErrNoCommit; any other failure is git's own error.
func (g Git) Commit(ctx context.Context, dir, expr string) (string, error) {
	if _, err := Expr.Value(expr + "^{commit}"); err != nil || strings.HasPrefix(expr, "-") {
		// A name that starts with a dash is no ref name go-gitrun's slot takes.
		// A name no revision can be spelled as names no commit.
		return "", ErrNoCommit
	}
	out, err := g.Read(ctx, dir, []string{"rev-parse", "--verify", "--quiet", "--end-of-options"}, Expr, expr+"^{commit}")
	if Silent(err) {
		return "", ErrNoCommit
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// MergeBase is the best common ancestor of a and b in dir.
func (g Git) MergeBase(ctx context.Context, dir, a, b string) (string, error) {
	out, err := g.Read(ctx, dir, []string{"merge-base", "--end-of-options"}, Expr, a, b)
	return strings.TrimSpace(out), err
}

// Blob is the content of the blob expr names, as written: no textconv, no
// filter. expr is <rev>:<path> or an object id.
func (g Git) Blob(ctx context.Context, dir, expr string) (string, error) {
	return g.Read(ctx, dir, []string{"cat-file", "blob", "--end-of-options"}, Expr, expr)
}

// Has is whether expr names an object in dir: false for any answer but a yes.
func (g Git) Has(ctx context.Context, dir, expr string) bool {
	_, err := g.Read(ctx, dir, []string{"cat-file", "-e", "--end-of-options"}, Expr, expr)
	return err == nil
}

// Kind is the type of the object obj names in dir: blob, tree, commit or tag.
func (g Git) Kind(ctx context.Context, dir, obj string) (string, error) {
	out, err := g.Read(ctx, dir, []string{"cat-file", "-t", "--end-of-options"}, Expr, obj)
	return strings.TrimSpace(out), err
}

// Size is the size in bytes of the object obj names in dir.
func (g Git) Size(ctx context.Context, dir, obj string) (int64, error) {
	out, err := g.Read(ctx, dir, []string{"cat-file", "-s", "--end-of-options"}, Expr, obj)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("git cat-file -s printed no size for %s", obj)
	}
	return n, nil
}

// Tag is the text of the tag object obj names in dir.
func (g Git) Tag(ctx context.Context, dir, obj string) (string, error) {
	return g.Read(ctx, dir, []string{"cat-file", "tag", "--end-of-options"}, Expr, obj)
}

// Tree lists the entries of rev in dir, NUL between records, for the literal
// path p ("" for the tree itself); recursive lists a folder's files, from the
// root of the repository.
func (g Git) Tree(ctx context.Context, dir, rev, p string, recursive bool) (string, error) {
	fixed := []string{"ls-tree", "-z"}
	if recursive {
		fixed = append(fixed, "-r", "--full-tree")
	}
	fixed = append(fixed, "--end-of-options")
	v := gg.Verb{Name: "list-tree", Args: append(Word(fixed...), gg.Slot(Expr))}
	vals, err := Values(Expr, rev)
	if err != nil {
		return "", err
	}
	if p != "" {
		v.Args = append(v.Args, gg.Word("--"), gg.Slot(Spec))
		sv, err := Spec.Value(p)
		if err != nil {
			return "", err
		}
		vals = append(vals, sv)
	}
	return g.Do(ctx, dir, v, vals...)
}

// Ancestor is whether a is an ancestor of b in dir: false for any answer but a yes.
func (g Git) Ancestor(ctx context.Context, dir, a, b string) bool {
	_, err := g.Read(ctx, dir, []string{"merge-base", "--is-ancestor", "--end-of-options"}, Expr, a, b)
	return err == nil
}

// Names is whether expr names an object in dir, as rev-parse --verify --quiet
// reads it: false for any answer but a yes.
func (g Git) Names(ctx context.Context, dir, expr string) bool {
	_, err := g.Read(ctx, dir, []string{"rev-parse", "--verify", "--quiet", "--end-of-options"}, Expr, expr)
	return err == nil
}
