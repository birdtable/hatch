package names

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"
	"github.com/birdtable/hatch/internal/commithead"
	"github.com/birdtable/hatch/internal/gitrun"
)

// scanner is the git a scan runs.
type scanner struct {
	git gitrun.Git
}

// want is the surfaces of a repository a scan was asked for: the tree, the
// branch, and, when base is not "", the commits past it.
type want struct {
	tree, branch bool
	base         string
}

// read reads the surfaces w names from the repository dir lies in. It fails
// closed: a folder in no work tree, a tree of no tracked file, a file that
// cannot be read, a base that is no commit of the clone and a log git's own
// count does not match are each an error, never an empty read. A tracked
// file gone from disk is left out of the files read, as a scan of the tree
// on disk reads it, and its path is still judged. A HEAD on no branch, as a
// pull request's checkout is, has no branch name to read, and the branch is
// left "".
func (s scanner) read(ctx context.Context, dir string, w want) (taken, error) {
	var t taken
	top, err := s.git.Top(ctx, dir)
	if err != nil {
		return t, err
	}
	if w.tree {
		t.tree = true
		if t.paths, err = s.git.Paths(ctx, top); err != nil {
			return t, err
		}
		if len(t.paths) == 0 {
			return t, fmt.Errorf("%w: git tracks no file here", ErrEmpty)
		}
		t.files = map[string][]byte{}
		for _, p := range t.paths {
			data, ok, err := gitrun.ReadTracked(top, p)
			if err != nil {
				return t, fmt.Errorf("a tracked file cannot be read: %w", err)
			}
			if ok {
				t.files[p] = data
			}
		}
	}
	if w.branch {
		if t.branch, err = s.branch(ctx, top); err != nil {
			return t, err
		}
	}
	if w.base != "" {
		if t.commits, t.rewrites, err = s.past(ctx, top, w.base); err != nil {
			return t, err
		}
	}
	return t, nil
}

// branch is the branch HEAD is on in dir, "" when it is on none.
//
// go-gitrun has no symbolic-ref, so it is read as rev-parse --symbolic-full-name
// HEAD, which prints HEAD for a HEAD on no branch. A branch with no commit yet
// is an error, as rev-parse cannot read it: no name is guessed.
func (s scanner) branch(ctx context.Context, dir string) (string, error) {
	out, err := s.git.Do(ctx, dir, verbBranch)
	if err != nil {
		return "", fmt.Errorf("the branch cannot be read: %w", err)
	}
	name := strings.TrimSpace(out)
	if name == "HEAD" {
		return "", nil
	}
	if short, ok := strings.CutPrefix(name, "refs/heads/"); ok {
		return short, nil
	}
	return strings.TrimPrefix(name, "refs/"), nil
}

var (
	verbBranch = gg.Verb{Name: "branch-name", Args: gitrun.Word("rev-parse", "--symbolic-full-name", "HEAD"), Max: 4096}
	verbCommit = gg.Verb{Name: "commit-of", Args: append(gitrun.Word("rev-parse", "-q", "--verify", "--end-of-options"), gg.Slot(gitrun.Expr)), Max: 4096}
	verbCount  = gg.Verb{Name: "count-commits", Args: append(gitrun.Word("rev-list", "--count", "--end-of-options"), gg.Slot(gitrun.Expr)), Max: 64}
	verbRefs   = gg.Verb{Name: "replace-refs", Args: gitrun.Word("for-each-ref", "--format=%(refname)", "refs/replace/"), Max: gitrun.MaxListing}
)

// past reads the commits of dir past base, newest first, each with its
// patch. It refuses a clone without base, and a log whose commits do not
// match git's own count of them. A replace ref, a grafts file or a shallow
// clone is a finding, and no commit is read.
func (s scanner) past(ctx context.Context, dir, base string) ([]commit, []string, error) {
	exprs, err := gitrun.Values(gitrun.Expr, base+"^{commit}")
	if err != nil {
		return nil, nil, errors.New("the base --base names is not a revision git can be asked for")
	}
	out, err := s.git.Do(ctx, dir, verbCommit, exprs...)
	from := strings.TrimSpace(out)
	if gitrun.Silent(err) || (err == nil && !commitID(from)) {
		return nil, nil, errors.New("the base --commits names is no commit of this clone, so what is past it cannot be told: fetch it first")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("git rev-parse: %w", err)
	}
	found, err := s.rewrites(ctx, dir)
	if err != nil || len(found) > 0 {
		return nil, found, err
	}
	span := from + "..HEAD"
	spanVals, err := gitrun.Values(gitrun.Expr, span)
	if err != nil {
		return nil, nil, err
	}
	count, err := s.git.Do(ctx, dir, verbCount, spanVals...)
	if err != nil {
		return nil, nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(count))
	if err != nil {
		return nil, nil, errors.New("git rev-list printed what is not a count of commits")
	}
	if s.git.R == nil {
		return nil, nil, errors.New("the Git has no go-gitrun: make it with gitrun.Open")
	}
	head, err := s.git.R.Resolve(ctx, dir, "HEAD")
	if err != nil {
		return nil, nil, err
	}
	entries, err := s.git.R.Log(ctx, dir, from, head)
	if err != nil {
		return nil, nil, err
	}
	if err := sameCount(len(entries), n); err != nil {
		return nil, nil, err
	}
	// Log answers each commit after its parents; the scan reads newest first.
	commits := make([]commit, 0, len(entries))
	ids := make([]string, 0, len(entries))
	for _, e := range slices.Backward(entries) {
		if !commitID(e.ID) {
			return nil, nil, errors.New("git log printed a commit in a shape the scan cannot read")
		}
		commits = append(commits, commit{id: e.ID, parents: e.Parents, author: e.Author.Email, committer: e.Committer.Email, message: e.Message})
		ids = append(ids, e.ID)
	}
	objs, err := s.git.Objects(ctx, dir, "commit", ids)
	if err != nil {
		return nil, nil, fmt.Errorf("read the commits: %w", err)
	}
	for i := range commits {
		commits[i].headers = commithead.Of(objs[i])
	}
	changes, err := s.git.R.Changes(ctx, dir, ids)
	if err != nil {
		return nil, nil, err
	}
	if len(changes) != len(commits) {
		return nil, nil, errors.New("git printed the changes of another number of commits than it was asked for")
	}
	for i := range commits {
		commits[i].written = writtenPaths(changes[i])
		if commits[i].patch, err = s.patch(ctx, dir, commits[i]); err != nil {
			return nil, nil, err
		}
	}
	return commits, nil, nil
}

// patch is what the commit c changes, against its first parent.
//
// The whole patch is read first. One past the diff read's cap is read again in batches of the paths c writes: a moved
// file, asked without the path it left, is read whole. A folder that became a file of its name is the exception, as
// git takes its path to name what was under the folder too, and can answer the file as a move with its changed lines
// alone: a batched read that holds a move is not used, and the commit stays refused. So does a root commit, which has
// no second commit to ask paths of, a commit with one file past the cap, and one that writes no path.
func (s scanner) patch(ctx context.Context, dir string, c commit) (string, error) {
	whole, err := s.git.R.CommitPatch(ctx, dir, c.id)
	if !errors.Is(err, gg.ErrPastCap) || len(c.parents) == 0 {
		return string(whole), err
	}
	diff, _, batched := gitrun.Batches(c.written, func(batch []string) ([]byte, error) {
		return s.git.R.PatchPaths(ctx, dir, c.parents[0], c.id, gg.Paths{Include: batch})
	})
	switch {
	case errors.Is(batched, gg.ErrPastCap), batched == nil && (len(diff) == 0 || bytes.Contains(diff, []byte("\nrename from "))):
		return "", err //nolint:wrapcheck // as above
	case batched != nil:
		// go-gitrun's text can quote a path, and a path that is a hit is never printed.
		return "", errors.New("git's patch of a commit past the cap cannot be read in batches")
	}
	return string(diff), nil
}

// commitID is whether id is a commit's full id as git prints it: 40 or 64
// lower-case hex digits, for SHA-1 or SHA-256.
func commitID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && strings.Trim(id, "0123456789abcdef") == ""
}

// rewrites is a finding for each way the repository in dir would show git a
// history other than the one a push of it sends: a ref under refs/replace/,
// which git shows in place of the commit it names, a grafts file, which
// gives a commit other parents, and a shallow clone, whose git shows a
// commit it holds without parents it does not. A scan refuses each by name
// before it reads history: that is plainer than undoing them, and a count of
// commits cannot see the shallow cut, as git counts the same cut history. A
// replace ref is named by the commit it replaces; one whose name is not a
// commit's id is not printed, as it may hold a name.
func (s scanner) rewrites(ctx context.Context, dir string) ([]string, error) {
	refs, err := s.git.Do(ctx, dir, verbRefs)
	if err != nil {
		return nil, err
	}
	var found []string
	for ref := range strings.FieldsSeq(refs) {
		if !commitID(strings.TrimPrefix(ref, "refs/replace/")) {
			ref = "a ref under refs/replace/ whose name is not a commit's id"
		}
		found = append(found, ref+": git shows another commit in place of the one it names, and the scan refuses it: delete it with git replace -d")
	}
	cut, err := s.git.Cut(ctx, dir)
	if err != nil {
		return nil, err
	}
	return append(found, cut...), nil
}

// writtenPaths is the path of each file the commit c adds, changes or changes
// the type of, and none of a file it removes, as go-gitrun's Changes answers
// it against the commit's first parent, a root commit's against nothing. The
// patch has no line to read a path from for a file with no line, an empty file
// among them.
func writtenPaths(c gg.CommitChanges) []string {
	var paths []string
	for _, f := range c.Files {
		if f.Status != 'D' && f.Path != "" {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// addedRun is one run of lines a patch adds to a file: the file's path, the
// line of the file the run starts on, and the lines.
type addedRun struct {
	path string
	line int
	text string
}

// hunkHead is a hunk's header, and the line of the new file it starts on.
var hunkHead = regexp.MustCompile(`^@@ -[0-9]+(?:,[0-9]+)? \+([0-9]+)(?:,[0-9]+)? @@`)

// parsePatch reads a patch patchArgs printed: the path each file it writes
// has, and each run of lines it adds. A file's header runs from its diff
// --git line to its first hunk, so a line it adds that looks like a header
// is read as a line.
func parsePatch(patch string) ([]string, []addedRun) {
	var r patchReader
	for line := range strings.SplitSeq(patch, "\n") {
		r.read(strings.TrimSuffix(line, "\r"))
	}
	r.flush()
	return r.paths, r.runs
}

// patchReader is parsePatch part way: what it has read, the file and the
// run it is in, whether it is in a file's header, and the line of the file
// the next added line lies on.
type patchReader struct {
	paths  []string
	runs   []addedRun
	cur    addedRun
	b      strings.Builder
	open   bool
	header bool
	next   int
}

// read reads one line of the patch.
func (r *patchReader) read(line string) {
	switch {
	case strings.HasPrefix(line, "diff --git "):
		r.flush()
		r.header, r.cur = true, addedRun{}
	case r.header && strings.HasPrefix(line, "@@"):
		r.flush()
		r.header = false
		if m := hunkHead.FindStringSubmatch(line); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				r.next = n
			}
		}
	case r.header:
		if p, ok := patchPath(line); ok {
			r.cur.path = p
			r.paths = append(r.paths, p)
		}
	case strings.HasPrefix(line, "+"):
		r.add(line[1:])
	case strings.HasPrefix(line, "@@"):
		r.flush()
		if m := hunkHead.FindStringSubmatch(line); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				r.next = n
			}
		}
	default:
		r.flush()
		if strings.HasPrefix(line, " ") {
			r.next++
		}
	}
}

// add adds one line to the run of added lines.
func (r *patchReader) add(text string) {
	if !r.open {
		r.open, r.cur.line = true, r.next
	} else {
		r.b.WriteByte('\n')
	}
	r.b.WriteString(text)
	r.next++
}

// flush ends the run of added lines, if one is open.
func (r *patchReader) flush() {
	if r.open {
		r.cur.text = r.b.String()
		r.runs = append(r.runs, r.cur)
		r.b.Reset()
		r.open = false
	}
}

// patchPath is the path a header line of a file names as the one written,
// unquoted when git quoted it: false for any other line, and for a file the
// commit removes.
func patchPath(line string) (string, bool) {
	p, ok := strings.CutPrefix(line, "+++ ")
	if !ok || p == "/dev/null" {
		return "", false
	}
	p = strings.TrimSuffix(p, "\t")
	if strings.HasPrefix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
	}
	return strings.TrimPrefix(p, "b/"), true
}

// sameCount is an error when the log read got commits and git's own count
// says n: the scan then did not read the history git counts.
func sameCount(got, n int) error {
	if got != n {
		return fmt.Errorf("git log printed %d commits past the base, and git rev-list counts %d", got, n)
	}
	return nil
}
