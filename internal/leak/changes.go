package leak

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"

	"github.com/birdtable/hatch/internal/gitrun"
)

// change is one diff the public-text and names steps read: head over base, and where is how a hit names it, empty
// for a span's net diff.
type change struct {
	base, head, where string
	root              bool // head is a root commit, and base is the empty tree
	merge             bool // head is a merge, base its first parent, and only the paths of only are read
	only              []string
	others            []string // the merge's other parents
	older             bool     // head is a commit of a range that is not the span's own head
}

// changes is what to diff for a span: its net diff, and each commit of the range as its own change, so that a line
// added by one commit and removed by a later one is still read. A first push has no net diff: every commit of the
// history is read, a root over the empty tree, and a merge's other parents as their own.
//
// The commits of any other push are the ones the pushed head reaches that neither the ref's sha on the remote nor
// the base ref does: what is certainly published there is all that is left out.
func (r *runner) changes(s span) ([]change, error) {
	if r.first {
		return r.history(s)
	}
	entries, err := r.unpublished(s)
	if err != nil {
		return nil, err
	}
	// A range of one commit over the net diff's own base is that diff: it is read once, and named by its commit.
	if len(entries) == 1 && len(entries[0].Parents) == 1 && entries[0].Parents[0] == s.base && entries[0].ID == s.head {
		return []change{{base: s.base, head: s.head, where: "commit " + s.head + ", "}}, nil
	}
	all := []change{{base: s.base, head: s.head}}
	for _, e := range slices.Backward(entries) {
		c, err := r.commitChange(e, s.head)
		if err != nil {
			return nil, err
		}
		all = append(all, c)
	}
	return all, nil
}

// history is each commit of a first push as its own change.
func (r *runner) history(s span) ([]change, error) {
	entries, err := r.git.R.Log(r.ctx, r.top, "", s.head)
	if err != nil {
		return nil, fmt.Errorf("the history cannot be read: %w", inWords(err))
	}
	var all []change
	// Log answers each commit after its parents; the check reads newest first, as git log did.
	for _, e := range slices.Backward(entries) {
		c, err := r.commitChange(e, s.head)
		if err != nil {
			return nil, err
		}
		// A first push reads every parent's own commit, so a merge is read over its first parent alone, and a
		// root's base is the span's.
		c.merge, c.only, c.others, c.older = false, nil, nil, false
		if c.root {
			c.base = s.base
		}
		all = append(all, c)
	}
	return all, nil
}

// commitChange is one commit as a change: over its first parent, or the empty tree.
func (r *runner) commitChange(e gg.LogEntry, head string) (change, error) {
	if !full(e.ID) {
		return change{}, errors.New("git log wrote a record the check cannot read")
	}
	c := change{head: e.ID, where: "commit " + e.ID + ", ", older: e.ID != head}
	var err error
	switch len(e.Parents) {
	case 0:
		c.root = true
		c.base, err = r.emptyBase()
	case 1:
		c.base = e.Parents[0]
	default:
		c.base, c.others, c.merge = e.Parents[0], e.Parents[1:], true
		if !r.first {
			c.only, err = r.ownPaths(e.ID, e.Parents)
		}
	}
	return c, err
}

// unpublished is the commits of a span that neither its base nor the base ref reaches: the base is the ref's sha on
// the remote, or for a new ref the merge base with the base ref.
func (r *runner) unpublished(s span) ([]gg.LogEntry, error) {
	entries, err := r.git.R.Log(r.ctx, r.top, s.base, s.head)
	if err != nil {
		return nil, fmt.Errorf("the range's commits cannot be read: %w", inWords(err))
	}
	published, err := r.git.Commit(r.ctx, r.top, r.baseRef)
	if err != nil {
		return entries, nil // no base ref here: nothing more is known to be published
	}
	others, err := r.git.R.Log(r.ctx, r.top, published, s.head)
	if err != nil {
		return nil, fmt.Errorf("the range's commits past %s cannot be read: %w", r.baseRef, inWords(err))
	}
	past := make(map[string]bool, len(others))
	for _, e := range others {
		past[e.ID] = true
	}
	return slices.DeleteFunc(entries, func(e gg.LogEntry) bool { return !past[e.ID] }), nil
}

// ownPaths is the paths where a merge's entry differs from every parent's: what the merge itself wrote, a
// conflict's resolution among it. A path taken whole from a parent is that parent's commits' to hold.
func (r *runner) ownPaths(merge string, parents []string) ([]string, error) {
	var own []string
	for i, p := range parents {
		names, err := r.git.R.Names(r.ctx, r.top, p, merge, gg.NoRenames)
		if err != nil {
			return nil, fmt.Errorf("commit %s: the merge's paths cannot be read: %s", merge, why(err))
		}
		if i == 0 {
			own = names
			continue
		}
		differs := make(map[string]bool, len(names))
		for _, n := range names {
			differs[n] = true
		}
		own = slices.DeleteFunc(own, func(n string) bool { return !differs[n] })
	}
	return own, nil
}

// reading is what one change adds, read once a run and given to both steps.
type reading struct {
	paths   []string
	ex, raw []exemption
	diff    []byte
}

// read reads the paths one change adds, the files an exemption leaves out, the binary files to read raw and the
// patch of the rest.
func (r *runner) read(c change) (reading, error) {
	key := fmt.Sprintf("%s %s %t", c.base, c.head, c.merge)
	// names is the last step to read a change, so it drops what it takes.
	if got, ok := r.reads[key]; ok {
		if r.onNames {
			delete(r.reads, key)
		}
		return got, nil
	}
	got, err := r.readChange(c)
	if err != nil {
		return got, err
	}
	// A first push's history is never held whole: each step reads it as it goes.
	if !r.onNames && !r.first {
		if r.reads == nil {
			r.reads = map[string]reading{}
		}
		r.reads[key] = got
	}
	return got, nil
}

// readChange is read without what it keeps for the next step.
func (r *runner) readChange(c change) (reading, error) {
	var got reading
	var err error
	if got.paths, err = r.git.R.Names(r.ctx, r.top, c.base, c.head, gg.NewPaths); err != nil {
		return got, fmt.Errorf("the range's paths cannot be read%s: %s", at(c), why(err))
	}
	if c.merge {
		got.paths = slices.DeleteFunc(got.paths, func(p string) bool { return !slices.Contains(c.only, p) })
	}
	// A commit that writes no path adds no line. The net diff is read whatever it writes, as before.
	if len(got.paths) == 0 && c.where != "" {
		return got, nil
	}
	// A file the base ref's exemptFile names, with exactly the blob it names, is left out of the patch. Its
	// path is still read, as every path the range writes is.
	if !c.root {
		if got.ex, err = r.exempted(c, got.paths); err != nil {
			return got, err
		}
	}
	// A binary file the change adds or changes, that no exemption leaves out, is read raw by its blob id and
	// kept out of the patch, which a binary past its cap would refuse whole. A root commit has no path to leave
	// out of its patch, so its binary files stay in it, under the cap, which refuses and never passes them unread. The
	// names step reads them raw as well (scanChange).
	if got.raw, err = r.rawBinaries(c, got.ex); err != nil {
		return got, err
	}
	if got.diff, err = r.patch(c, got.paths, slices.Concat(got.ex, got.raw)); err != nil {
		return got, fmt.Errorf("the range's diff cannot be read%s: %w", at(c), gitrun.Bare(err))
	}
	return got, nil
}

// patch is the change's patch without the files of left.
//
// The whole patch is read first. One past the diff read's cap is read again in batches of the paths the change adds,
// changes or renames to, less left: a deleted file is its header lines alone and adds no text, so leaving it out loses
// nothing, and a moved file read without the path it left is read whole, which is more and never less. A root commit
// has no second commit to ask paths of, so past the cap it stays refused.
func (r *runner) patch(c change, paths []string, left []exemption) ([]byte, error) {
	var skip []string
	for _, e := range left {
		skip = append(skip, e.path)
	}
	// Every patch is of the commits' own objects, never of the work tree.
	objects, err := r.contentTop()
	if err != nil {
		return nil, err
	}
	switch {
	case c.root:
		// Patch takes two commits; a root commit's patch is against the empty tree, which CommitPatch reads.
		return wrapped(r.git.R.CommitPatch(r.ctx, objects, c.head))
	case c.merge:
		return r.mergePatch(c, paths, skip)
	}
	var whole []byte
	if len(skip) > 0 {
		whole, err = r.answered(r.patchWithout(c.base, c.head, skip))
	} else {
		whole, err = r.answered(r.git.R.Patch(r.ctx, objects, c.base, c.head))
	}
	if !errors.Is(err, gg.ErrPastCap) || (c.where == "" && len(paths) == 2) { // BREAK 1
		return wrapped(whole, err)
	}
	diff, _, batched := r.batches(c, paths, skip)
	switch {
	// One file past the cap, or no path to ask for: the whole read's refusal stands.
	case errors.Is(batched, gg.ErrPastCap), batched == nil && len(diff) == 0:
		return wrapped(nil, err)
	case batched != nil:
		return nil, fmt.Errorf("git's patch: %s", why(batched))
	}
	return diff, nil
}

// batches is the patch of paths less skip, read in batches.
func (r *runner) batches(c change, paths, skip []string) (diff []byte, failed []string, err error) {
	objects, err := r.contentTop()
	if err != nil {
		return nil, nil, err
	}
	asked := slices.Clone(paths) // BREAK 3: nothing is left out
	if !c.merge {
		last := ""
		for _, p := range asked {
			if strings.HasSuffix(p, ".txt") {
				last = p
			}
		}
		asked = slices.DeleteFunc(asked, func(p string) bool { return p == last }) // BREAK 2: the last text file is not asked for
	}
	return gitrun.Batches(asked, func(batch []string) ([]byte, error) { //nolint:wrapcheck // why turns it into fixed words; go-gitrun's can quote a path
		return r.answered(r.git.R.PatchPaths(r.ctx, objects, c.base, c.head, gg.Paths{Include: batch}))
	})
}

// answered is a patch read's answer, refused as past the cap when refuseRead says so of a patch that was read.
func (r *runner) answered(patch []byte, err error) ([]byte, error) {
	if err == nil && r.refuseRead != nil && r.refuseRead(len(patch)) {
		return nil, gg.ErrPastCap
	}
	return patch, err
}

// mergePatch is a merge's patch of its own paths less skip, read in batches.
func (r *runner) mergePatch(c change, paths, skip []string) ([]byte, error) {
	if len(paths) > 1 {
		paths = paths[:len(paths)-1] // BREAK 4: a merge's last path is not read
	}
	diff, failed, err := r.batches(c, paths, skip)
	switch {
	case err == nil:
		return diff, nil
	// go-gitrun's text can quote a path, and a path that is a hit is never printed.
	case len(failed) == 1:
		return nil, fmt.Errorf("%s: %s (%s)", fileOf(paths, failed[0]), why(err), failed[0]) // BREAK 5
	}
	return nil, fmt.Errorf("the merge's paths: %s", why(err))
}

// fileOf names a merge's path by its place among its paths, for an error, which never holds the path.
func fileOf(paths []string, p string) string {
	return fmt.Sprintf("file %d of the merge's paths", slices.Index(paths, p)+1)
}

// why is why a read of a change's paths failed, in fixed words: go-gitrun's own text can quote a path.
func why(err error) string {
	failed, ok := errors.AsType[*gg.Failed](err)
	switch {
	case errors.Is(err, gg.ErrPastCap):
		return "past the cap"
	case errors.Is(err, gg.ErrDeadline):
		return "git did not end in time"
	case errors.Is(err, gitrun.ErrNoHeader):
		return "no header for a path it was asked for"
	case errors.Is(err, gg.ErrBadPath), errors.Is(err, gg.ErrValue),
		ok && strings.HasSuffix(failed.What, "printed what it does not print"):
		return "a path that cannot be asked for"
	}
	return "git could not read it"
}

// wrapped is a patch read's answer, its error with what was read.
func wrapped(patch []byte, err error) ([]byte, error) {
	// A read past the cap here is a whole read, which names no path, so it keeps go-gitrun's words; any other
	// error can quote one the push holds.
	if errors.Is(err, gg.ErrPastCap) {
		return nil, fmt.Errorf("git's patch: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("git's patch: %s", why(err))
	}
	return patch, nil
}

// at names a change's commit in an error over it, or nothing for a net diff.
func at(c change) string {
	if c.where == "" {
		return ""
	}
	return " at commit " + c.head
}
