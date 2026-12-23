package gitrun

import (
	"errors"
	"strconv"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"
)

// batchBytes is the bytes of pathspec past which one read of a patch names no more, well under Windows's command line.
const batchBytes = 8000

// ErrNoHeader is a batch whose patch has no header for one of the paths it asked for.
var ErrNoHeader = errors.New("git's patch has no header for a path it was asked for")

// Batches is the patch of paths, read a batch at a time: each batch holds at most batchBytes of pathspec, and one git
// prints past its cap is split in two, down to one path. Each path differs between the two trees, so each has a header
// in the patch of its batch: one without is ErrNoHeader, never a clean file. Any other error ends the read. On an
// error, failed is the batch it came from. go-gitrun's own text can quote a path, so a caller never prints err as it
// is.
func Batches(paths []string, read func(batch []string) ([]byte, error)) (patch []byte, failed []string, err error) {
	var all []byte
	var one func(batch []string) ([]string, error)
	one = func(batch []string) ([]string, error) {
		part, err := read(batch)
		switch {
		case errors.Is(err, gg.ErrPastCap) && len(batch) > 1:
			half := len(batch) / 2
			if bad, err := one(batch[:half]); err != nil {
				return bad, err
			}
			return one(batch[half:])
		case err != nil:
			return batch, err
		}
		if !headed(part, batch) {
			return batch, ErrNoHeader
		}
		all = append(all, part...)
		return nil, nil
	}
	start, size := 0, 0
	for i, p := range paths {
		size += len(":(literal)") + len(p) + 1
		if size < batchBytes && i != len(paths)-1 {
			continue
		}
		if bad, err := one(paths[start : i+1]); err != nil {
			return nil, bad, err
		}
		start, size = i+1, 0
	}
	return all, nil, nil
}

// headed is whether patch has a header for each of paths: a diff --git line that names the path on both sides, or the
// rename to line of a path a file was moved to. No line a file adds or removes starts as either does.
func headed(patch []byte, paths []string) bool {
	named := map[string]bool{}
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	for line := range strings.SplitSeq(string(patch), "\n") {
		if to, ok := strings.CutPrefix(line, "rename to "); ok {
			named[unquoted(to)] = true
			continue
		}
		sides, ok := strings.CutPrefix(line, "diff --git ")
		if !ok {
			continue
		}
		if strings.HasSuffix(sides, `"`) {
			if i := strings.LastIndex(sides, ` "b/`); i >= 0 {
				named[strings.TrimPrefix(unquoted(sides[i+1:]), "b/")] = true
			}
			continue
		}
		// An unquoted pair of one path is "a/p b/p", so p is the second half of it, spaces and all.
		if n := (len(sides) - len("a/ b/")) / 2; n > 0 {
			if p := sides[len(sides)-n:]; sides == "a/"+p+" b/"+p {
				named[p] = true
			}
		}
	}
	for p := range want {
		if !named[p] {
			return false
		}
	}
	return true
}

// unquoted is a path of a patch's header as it is in the tree: git quotes one as a C string.
func unquoted(p string) string {
	if strings.HasPrefix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			return u
		}
	}
	return p
}
