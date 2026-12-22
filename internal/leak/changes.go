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
	older             bool // head is a commit of a range that is not the span's own head
}

// changes is what to diff for a span: its net diff, and each commit of the range as its own change, so that a line
// added by one commit and removed by a later one is still read. A first push has no net diff: every commit of the
// history is read, a root over the empty tree, and a merge's other parents as their own.
//
// The commits of any other push are the ones the pushed head reaches that neither the ref's sha on the remote nor
// the base ref does: what is certainly published there is all that is left out.
func (r *runner) changes(s span) ([]change, error) {
	var all []change
	if r.first {
		entries, err := r.git.R.Log(r.ctx, r.top, "", s.head)
		if err != nil {
			return nil, fmt.Errorf("the history cannot be read: %v", gitrun.Bare(err))
		}
		// Log answers each commit after its parents; the check reads newest first, as git log did.
		for _, e := range slices.Backward(entries) {
			if !full(e.ID) {
				return nil, errors.New("git log wrote a record the check cannot read")
			}
			c := change{base: s.base, head: e.ID, where: "commit " + e.ID + ", "}
			if len(e.Parents) > 0 {
				c.base = e.Parents[0]
			} else {
				c.root = true
			}
			all = append(all, c)
		}
		return all, nil
	}
	entries, err := r.unpublished(s)
	if err != nil {
		return nil, err
	}
	// A range of one commit over the net diff's own base is that diff: it is read once, and named by its commit.
	if len(entries) == 1 && len(entries[0].Parents) == 1 && entries[0].Parents[0] == s.base && entries[0].ID == s.head {
		return []change{{base: s.base, head: s.head, where: "commit " + s.head + ", "}}, nil
	}
	all = append(all, change{base: s.base, head: s.head})
	for _, e := range slices.Backward(entries) {
		if !full(e.ID) {
			return nil, errors.New("git log wrote a record the check cannot read")
		}
		c := change{head: e.ID, where: "commit " + e.ID + ", ", older: e.ID != s.head}
		switch len(e.Parents) {
		case 0:
			c.root = true
			if c.base, err = r.emptyBase(); err != nil {
				return nil, err
			}
		case 1:
			c.base = e.Parents[0]
		default:
			c.base, c.merge = e.Parents[0], true
			if c.only, err = r.ownPaths(e.ID, e.Parents); err != nil {
				return nil, err
			}
		}
		all = append(all, c)
	}
	return all, nil
}

// unpublished is the commits of a span that neither its base nor the base ref reaches: the base is the ref's sha on
// the remote, or for a new ref the merge base with the base ref.
func (r *runner) unpublished(s span) ([]gg.LogEntry, error) {
	entries, err := r.git.R.Log(r.ctx, r.top, s.base, s.head)
	if err != nil {
		return nil, fmt.Errorf("the range's commits cannot be read: %v", gitrun.Bare(err))
	}
	published, err := r.git.Commit(r.ctx, r.top, r.baseRef)
	if err != nil {
		return entries, nil // no base ref here: nothing more is known to be published
	}
	others, err := r.git.R.Log(r.ctx, r.top, published, s.head)
	if err != nil {
		return nil, fmt.Errorf("the range's commits past %s cannot be read: %v", r.baseRef, gitrun.Bare(err))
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
			return nil, fmt.Errorf("commit %s: the merge's paths cannot be read: %v", merge, gitrun.Bare(err))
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
	if got, ok := r.reads[key]; ok {
		return got, nil
	}
	var got reading
	var err error
	if got.paths, err = r.git.R.Names(r.ctx, r.top, c.base, c.head, gg.NewPaths); err != nil {
		return got, fmt.Errorf("the range's paths cannot be read%s: %v", at(c), gitrun.Bare(err))
	}
	if c.merge {
		got.paths = slices.DeleteFunc(got.paths, func(p string) bool { return !slices.Contains(c.only, p) })
	}
	// A commit that writes no path adds no line. The net diff is read whatever it writes, as before.
	if len(got.paths) > 0 || c.where == "" {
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
			return got, fmt.Errorf("the range's diff cannot be read%s: %v", at(c), gitrun.Bare(err))
		}
	}
	if r.reads == nil {
		r.reads = map[string]reading{}
	}
	r.reads[key] = got
	return got, nil
}

// mergeBatch is the bytes of path past which one read of a merge's patch names no more, well under Windows's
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
		return r.git.R.CommitPatch(r.ctx, r.top, c.head)
	case c.merge:
		var diff []byte
		var batch []string
		size := 0
		for i, p := range paths {
			if !slices.Contains(skip, p) {
				batch = append(batch, p)
				size += len(p)
			}
			if len(batch) > 0 && (size >= mergeBatch || i == len(paths)-1) {
				part, err := r.git.R.PatchPaths(r.ctx, r.top, c.base, c.head, gg.Paths{Include: batch})
				if err != nil {
					return nil, err
				}
				diff = append(diff, part...)
				batch, size = nil, 0
			}
		}
		return diff, nil
	case len(skip) > 0:
		return r.patchWithout(c.base, c.head, skip)
	}
	return r.git.R.Patch(r.ctx, r.top, c.base, c.head)
}

// at names a change's commit in an error over it, or nothing for a net diff.
func at(c change) string {
	if c.where == "" {
		return ""
	}
	return " at commit " + c.head
}
