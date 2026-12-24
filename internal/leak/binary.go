package leak

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// binaryCap is the most bytes one binary file a push adds or changes may hold: 60 MiB, under go-gitrun's BlobTo
// limit (64 MiB less 97 bytes). A binary past it is refused by its place and size, never passed unread. BlobTo holds
// up to about twice its limit when the reader is slower than git, and the files are read one at a time.
const binaryCap = 60 << 20

// unreadable is git's line for an object it does not hold. It names an object id and nothing else, so it can be
// printed: no other line of git's is, as one may quote a path a list hits.
var unreadable = regexp.MustCompile(`(?m)^fatal: unable to read [0-9a-f]{40,64}$`)

// binaries is each regular file the change adds or changes that git judges binary, as an exemption names it: the
// path, and the blob id the file has at the change's head. It is git's own rule, one NUL byte among the first 8000,
// asked of git diff-tree --numstat, which prints - for a binary file, with the attributes of the empty tree, so no
// .gitattributes of the branch turns a file's diff off or on. A deleted file, a symbolic link and a submodule are
// no regular file at head and are left out. A change that is a root commit is read over the empty tree.
func (r *runner) binaries(c change) ([]exemption, error) {
	if !full(c.base) || !full(c.head) {
		return nil, fmt.Errorf("%s%s: the range's ends are no full object names, so its binary files cannot be listed", c.where, "the diff")
	}
	tree, err := r.emptyBase()
	if err != nil {
		return nil, fmt.Errorf("%sthe empty tree cannot be read: %w", c.where, inWords(err))
	}
	objects, err := r.contentTop()
	if err != nil {
		return nil, fmt.Errorf("%sthe range's binary files cannot be listed: %w", c.where, err)
	}
	g := r.git
	g.MaxOutput = 16 << 20
	res, err := g.Run(r.ctx, objects, "--attr-source="+tree, "diff-tree", "-r", "-z", "--numstat", "--no-renames", "--no-ext-diff", "--no-textconv", c.base, c.head)
	if err != nil {
		return nil, fmt.Errorf("%sthe range's binary files cannot be listed: %w", c.where, inWords(err))
	}
	if res.Code != 0 {
		said := ""
		if line := unreadable.Find(res.Stderr); line != nil {
			said = ": " + string(line)
		}
		return nil, fmt.Errorf("%sgit could not list the range's binary files%s", c.where, said)
	}
	var out []exemption
	for rec := range strings.SplitSeq(string(res.Stdout), "\x00") {
		p, ok := strings.CutPrefix(rec, "-\t-\t")
		if !ok || p == "" {
			continue
		}
		meta, err := r.entry(c.head, p)
		if err != nil {
			return nil, err
		}
		mode, kind, id, ok := splitEntry(meta)
		if ok && kind == "blob" && (mode == "100644" || mode == "100755") {
			out = append(out, exemption{path: p, blob: id})
		}
	}
	return out, nil
}

// readBinaries reads each binary of bins raw, by blob id, in the overlapping pieces an exemption's blob is read in,
// against the matcher of this step, one at a time and under the step's timeout. A hit is named by its path, or by
// the file's number among the change's paths when a list hits the path, and never printed. A binary past
// binaryCap is refused by that place and its size.
func (r *runner) readBinaries(classes []class, names bool, bins []exemption, paths []string, where string) (int, []string, error) {
	if len(bins) == 0 {
		return 0, nil, nil
	}
	if err := overlapHolds(classes); err != nil {
		return 0, nil, err
	}
	m, err := newMatcher(classes, names)
	if err != nil {
		return 0, nil, err
	}
	idLen, err := r.idLength()
	if err != nil {
		return 0, nil, err
	}
	m.binary = true
	ctx, cancel := context.WithTimeoutCause(r.ctx, r.timeout, fmt.Errorf("--timeout %v passed", r.timeout))
	defer cancel()
	var found []string
	for _, e := range bins {
		place := e.path
		if hide, err := r.hidden(e.path); err != nil {
			return 0, nil, err
		} else if hide {
			place = fmt.Sprintf("file %d of the range's paths", slices.Index(paths, e.path)+1)
		}
		place = where + place
		// A failed read names the file by its number alone. The size refusal names it as a finding does.
		numbered := fmt.Sprintf("%sfile %d of the range's paths", where, slices.Index(paths, e.path)+1)
		m.short = 0
		rd, err := r.readBlob(ctx, e, idLen, []*matcher{m}, numbered, place)
		if err != nil {
			return 0, nil, err
		}
		if rd.id != e.blob {
			found = append(found, place+": read as another blob than the file's (the object store holds other bytes under its id)")
			continue
		}
		for _, h := range rd.hits {
			found = append(found, fmt.Sprintf("%s, piece %d of %d: %d hits of %s", place, h.piece, rd.pieces, h.count, h.what))
		}
		if m.short > 0 {
			r.short = append(r.short, fmt.Sprintf("%s: %d", place, m.short))
		}
	}
	return len(bins), found, nil
}

// rawBinaries returns the binary files c adds or changes that ex, the exemptions already leaving files out, does
// not name: the ones read raw. A root commit has no path to leave out of its patch, so it returns none, and its
// binary files stay in the patch, under the cap, which refuses them and never passes them unread. The names step
// reads them raw as well (scanChange).
func (r *runner) rawBinaries(c change, ex []exemption) ([]exemption, error) {
	if c.root {
		return nil, nil
	}
	bins, err := r.binaries(c)
	if err != nil {
		return nil, err
	}
	var raw []exemption
	for _, b := range bins {
		if c.merge && !slices.Contains(c.only, b.path) {
			continue
		}
		if !slices.ContainsFunc(ex, func(e exemption) bool { return e.path == b.path }) {
			raw = append(raw, b)
		}
	}
	return raw, nil
}
