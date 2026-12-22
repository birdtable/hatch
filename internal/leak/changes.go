package leak

import (
	"errors"
	"fmt"
	"slices"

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
		return nil, fmt.Errorf("the history cannot be read: %w", gitrun.Bare(err))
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
		return nil, fmt.Errorf("the range's commits cannot be read: %w", gitrun.Bare(err))
	}
	published, err := r.git.Commit(r.ctx, r.top, r.baseRef)
	if err != nil {
		return entries, nil // no base ref here: nothing more is known to be published
	}
	others, err := r.git.R.Log(r.ctx, r.top, published, s.head)
	if err != nil {
		return nil, fmt.Errorf("the range's commits past %s cannot be read: %w", r.baseRef, gitrun.Bare(err))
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
			return nil, fmt.Errorf("commit %s: the merge's paths cannot be read: %w", merge, gitrun.Bare(err))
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
	others  []parentReading // a merge's patch over each other parent
}

// parentReading is a merge's patch over one parent past the first, and the paths it shows no lines of, being binary
// there: that parent is not asked whether it holds a line of those.
type parentReading struct {
	diff   []byte
	binary []string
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
		return got, fmt.Errorf("the range's paths cannot be read%s: %w", at(c), gitrun.Bare(err))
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
	// out of its patch, so its binary files stay in it, under the cap, which refuses and never passes them unread.
	if got.raw, err = r.rawBinaries(c, got.ex); err != nil {
		return got, err
	}
	if got.diff, err = r.patch(c, got.paths, slices.Concat(got.ex, got.raw)); err != nil {
		return got, fmt.Errorf("the range's diff cannot be read%s: %w", at(c), gitrun.Bare(err))
	}
	for _, p := range c.others {
		o, err := r.overParent(c, p, got)
		if err != nil {
			return got, err
		}
		got.others = append(got.others, o)
	}
	return got, nil
}

// overParent is the merge c's patch over its parent p, of the paths got reads over the first parent.
func (r *runner) overParent(c change, p string, got reading) (parentReading, error) {
	c.base = p
	bins, err := r.binaries(c)
	if err != nil {
		return parentReading{}, err
	}
	var o parentReading
	for _, b := range bins {
		o.binary = append(o.binary, b.path)
	}
	left := slices.Concat(got.ex, got.raw, bins)
	if o.diff, err = r.patch(c, got.paths, left); err != nil {
		return o, fmt.Errorf("the range's diff cannot be read%s: %w", at(c), gitrun.Bare(err))
	}
	return o, nil
}

// mergeBatch is the bytes of pathspec past which one read of a merge's patch names no more, well under Windows's
// command line.
const mergeBatch = 8000

// patch is the change's patch without the files of left.
func (r *runner) patch(c change, paths []string, left []exemption) ([]byte, error) {
	var skip []string
	for _, e := range left {
		skip = append(skip, e.path)
	}
	switch {
	case c.root:
		// Patch takes two commits; a root commit's patch is against the empty tree, which CommitPatch reads.
		return wrapped(r.git.R.CommitPatch(r.ctx, r.top, c.head))
	case c.merge:
		// The paths the parent has and the merge does not go with every read, so that git sees a rename and a line
		// the parent holds under the old name is not read as added.
		gone, err := r.gone(c.base, c.head)
		if err != nil {
			return nil, err
		}
		fixed := 0
		for _, p := range gone {
			fixed += len(":(literal)") + len(p) + 1
		}
		var diff []byte
		var batch []string
		size := fixed
		for i, p := range paths {
			if !slices.Contains(skip, p) {
				batch = append(batch, p)
				size += len(":(literal)") + len(p) + 1
			}
			if len(batch) > 0 && (size >= mergeBatch || i == len(paths)-1) {
				part, err := r.git.R.PatchPaths(r.ctx, r.top, c.base, c.head, gg.Paths{Include: slices.Concat(batch, gone)})
				if err != nil {
					return wrapped(nil, err)
				}
				diff = append(diff, part...)
				batch, size = nil, fixed
			}
		}
		return diff, nil
	case len(skip) > 0:
		return r.patchWithout(c.base, c.head, skip)
	}
	return wrapped(r.git.R.Patch(r.ctx, r.top, c.base, c.head))
}

// gone is the paths base has and head does not, a renamed file's old name among them.
func (r *runner) gone(base, head string) ([]string, error) {
	all, err := r.git.R.Names(r.ctx, r.top, base, head, gg.NoRenames)
	if err != nil {
		return nil, fmt.Errorf("the merge's paths: %w", gitrun.Bare(err))
	}
	written, err := r.git.R.Names(r.ctx, r.top, base, head, gg.NewPaths)
	if err != nil {
		return nil, fmt.Errorf("the merge's paths: %w", gitrun.Bare(err))
	}
	return slices.DeleteFunc(all, func(p string) bool { return slices.Contains(written, p) }), nil
}

// wrapped is a patch read's answer, its error with what was read.
func wrapped(patch []byte, err error) ([]byte, error) {
	if err != nil {
		return nil, fmt.Errorf("git's patch: %w", err)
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
