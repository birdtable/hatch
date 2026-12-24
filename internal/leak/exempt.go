package leak

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"

	"github.com/birdtable/hatch/internal/gitrun"
)

// exemptFile is the list of files whose content public-text and names leave unread. The base ref's entries count as
// they are. An entry the push adds or changes exempts nothing in that push.
const exemptFile = ".hatch-exempt"

// exemption is one line of exemptFile: a path, and the blob id the pushed file at that path must have for its
// content to be left out. A file at that path with any other content is read as usual.
type exemption struct {
	path, blob string
}

// exemptions reads exemptFile from the base ref, once a run. No file there, or a first push, which has no base ref,
// is no exemptions. A file that is no regular file, or a line that is malformed, is an error: the step is exit 2,
// never a pass.
func (r *runner) exemptions() ([]exemption, error) {
	if r.exempt.read {
		return r.exempt.list, r.exempt.err
	}
	r.exempt.read = true
	r.exempt.list, r.exempt.err = r.readExemptions()
	return r.exempt.list, r.exempt.err
}

func (r *runner) readExemptions() ([]exemption, error) {
	if r.first {
		return nil, nil
	}
	if _, err := r.git.Commit(r.ctx, r.top, r.baseRef); err != nil {
		return nil, nil
	}
	meta, err := r.entry(r.baseRef, exemptFile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", exemptFile, err)
	}
	if meta == "" {
		return nil, nil
	}
	mode, kind, id, ok := splitEntry(meta)
	if !ok || kind != "blob" || (mode != "100644" && mode != "100755") {
		return nil, fmt.Errorf("%s at %s is no regular file, so what it exempts is unknown", exemptFile, r.baseRef)
	}
	idLen, err := r.idLength()
	if err != nil {
		return nil, err
	}
	text, err := r.git.Blob(r.ctx, r.top, id)
	if err != nil {
		return nil, fmt.Errorf("%s at %s cannot be read: %w", exemptFile, r.baseRef, inWords(err))
	}
	list, err := parseExemptions(text, idLen)
	if err != nil {
		return nil, fmt.Errorf("%s at %s is refused: %w", exemptFile, r.baseRef, err)
	}
	return list, nil
}

// idLength is the length in hex of an object id in this repository: 40 for sha1, 64 for sha256, as git says.
func (r *runner) idLength() (int, error) {
	if r.idLen > 0 {
		return r.idLen, nil
	}
	f, err := r.git.Read(r.ctx, r.top, []string{"rev-parse", "--show-object-format"}, gitrun.Expr)
	if err != nil {
		return 0, fmt.Errorf("git's object format cannot be read: %w", inWords(err))
	}
	switch strings.TrimSpace(f) {
	case "sha1":
		r.idLen = 40
		return r.idLen, nil
	case "sha256":
		r.idLen = 64
		return r.idLen, nil
	}
	return 0, errors.New("git's object format is neither sha1 nor sha256, so an exemption's blob id cannot be read")
}

// splitEntry reads ls-tree's "<mode> <type> <id>".
func splitEntry(meta string) (mode, kind, id string, ok bool) {
	f := strings.Split(meta, " ")
	if len(f) != 3 {
		return "", "", "", false
	}
	return f[0], f[1], f[2], true
}

// parseExemptions reads exemptFile's text: one "<blob id> <path>" a line, the id idLen lower-case hex digits and
// the path exact, clean and relative to the repository's root. A blank line, or one whose first other character
// is #, is skipped. Any other line that is not one entry, and a path named twice, is an error naming its line.
func parseExemptions(text string, idLen int) ([]exemption, error) {
	var out []exemption
	seen := map[string]int{}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		n := i + 1
		id, p, ok := strings.Cut(line, " ")
		if !ok || len(id) != idLen || !isHexLower(id) {
			return nil, fmt.Errorf("line %d is not a %d-digit blob id, a space and a path", n, idLen)
		}
		if why := badPath(p); why != "" {
			return nil, fmt.Errorf("line %d: the path %s", n, why)
		}
		if first, dup := seen[p]; dup {
			return nil, fmt.Errorf("line %d names the path of line %d again", n, first)
		}
		seen[p] = n
		out = append(out, exemption{path: p, blob: id})
	}
	return out, nil
}

func isHexLower(s string) bool {
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// badPath says why p is no exact, clean path relative to the repository's root, or "" when it is one.
func badPath(p string) string {
	switch {
	case p == "":
		return "is empty"
	case strings.HasPrefix(p, "/"):
		return "is absolute"
	case strings.ContainsAny(p, "*?[\\"):
		return "holds *, ?, [ or \\: a path is exact, never a pattern"
	case path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return "is not clean: no empty, . or .. part, and no / at its end"
	case strings.TrimSpace(p) != p:
		return "starts or ends with a space"
	}
	for _, c := range p {
		if c < 0x20 || c == 0x7f {
			return "holds a control character"
		}
	}
	for _, part := range strings.Split(p, "/") {
		if strings.EqualFold(part, ".git") {
			return "has a .git part"
		}
	}
	return ""
}

// exempted is the exemptions whose path the change writes with exactly the exempted blob, at the change's head: the
// base ref's alone. changed is the paths the change adds, changes or renames
// to. A path whose file at head is any other blob, or no regular file, is read as usual.
func (r *runner) exempted(c change, changed []string) ([]exemption, error) {
	list, err := r.exemptions()
	if err != nil {
		return nil, err
	}
	var out []exemption
	for _, e := range list {
		if !slices.Contains(changed, e.path) {
			continue
		}
		meta, err := r.entry(c.head, e.path)
		if err != nil {
			return nil, err
		}
		mode, kind, id, ok := splitEntry(meta)
		if ok && kind == "blob" && (mode == "100644" || mode == "100755") && id == e.blob {
			out = append(out, e)
		}
	}
	return out, nil
}

// patchWithout is the range's patch with the files at paths left out.
//
// It is go-gitrun's PatchPaths with paths as Exclude alone: every other file the range changes, read as Patch reads
// it, each path a literal file name, never a pattern.
func (r *runner) patchWithout(base, head string, paths []string) ([]byte, error) {
	objects, err := r.contentTop()
	if err != nil {
		return nil, err
	}
	return r.git.R.PatchPaths(r.ctx, objects, base, head, gg.Paths{Exclude: paths}) //nolint:wrapcheck // patch wraps it, as it does Patch's
}
