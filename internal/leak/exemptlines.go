package leak

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// lineFile is the list of lines whose email address public-text lets pass: verbatim licence text, which may not be
// changed, holds its authors' addresses. One entry a line: "<sha256> <path>", the sha256 in 64 lower-case hex digits
// of one line's bytes (without its line ending), and the path exact, clean and relative to the repository's root.
// A line added to that path passes the email class of public-text only when its sha256 is listed for that path, so
// any edit to the line, or the line in another file, is read as usual. It relaxes the email class and no other:
// every other class of public-text, the names step and the secrets step read the line as they would without it.
//
// Like exemptFile it is read from the base ref. The entries a push adds or changes in it count in that push, and
// that push's report names each by its number in the pushed list, so a push cannot allow its own lines silently.
const lineFile = ".hatch-exempt-email"

// emailClass is the name, in patterns.json, of the class lineFile relaxes.
const emailClass = "email"

// lineEntry is one entry of lineFile.
type lineEntry struct {
	sum, path string
}

// lineSource says where an entry the run allowed a line by came from: its place in a report, never its path.
type lineSource struct {
	entry  int
	pushed bool
}

func (s lineSource) String() string {
	if s.pushed {
		return fmt.Sprintf("entry %d of the pushed %s", s.entry, lineFile)
	}
	return fmt.Sprintf("entry %d of %s at the base ref", s.entry, lineFile)
}

// lineSum is the sha256 an entry holds for line.
func lineSum(line string) string {
	s := sha256.Sum256([]byte(line))
	return hex.EncodeToString(s[:])
}

// parseLineEntries reads lineFile's text: one "<sha256> <path>" a line. A blank line, or one whose first other
// character is #, is skipped. Any other line that is not one entry, and a pair named twice, is an error naming its
// line.
func parseLineEntries(text string) ([]lineEntry, error) {
	var out []lineEntry
	seen := map[lineEntry]int{}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		n := i + 1
		sum, p, ok := strings.Cut(line, " ")
		if !ok || len(sum) != sha256.Size*2 || !isHexLower(sum) {
			return nil, fmt.Errorf("line %d is not a 64-digit sha256, a space and a path", n)
		}
		if why := badPath(p); why != "" {
			return nil, fmt.Errorf("line %d: the path %s", n, why)
		}
		e := lineEntry{sum, p}
		if first, dup := seen[e]; dup {
			return nil, fmt.Errorf("line %d names the same sha256 and path as line %d", n, first)
		}
		seen[e] = n
		out = append(out, e)
	}
	return out, nil
}

// lineEntries reads lineFile from the base ref, once a run. No file there, or a first push, which has no base ref,
// is no entries. A file that is no regular file, or an entry that is malformed, is an error: exit 2, never a pass.
func (r *runner) lineEntries() ([]lineEntry, error) {
	if !r.lines.read {
		r.lines.read = true
		r.lines.list, r.lines.err = r.readLineEntries()
	}
	return r.lines.list, r.lines.err
}

func (r *runner) readLineEntries() ([]lineEntry, error) {
	if r.first {
		return nil, nil
	}
	if _, err := r.git.Commit(r.ctx, r.top, r.baseRef); err != nil {
		return nil, nil
	}
	list, err := r.listAt(r.baseRef, "at "+r.baseRef)
	return list, err
}

// listAt is the entries of lineFile at rev, none when it holds no file there; where is the words that say which
// ref an error is about.
func (r *runner) listAt(rev, where string) ([]lineEntry, error) {
	meta, err := r.entry(rev, lineFile)
	if err != nil {
		return nil, err
	}
	if meta == "" {
		return nil, nil
	}
	mode, kind, id, ok := splitEntry(meta)
	if !ok || kind != "blob" || (mode != "100644" && mode != "100755") {
		return nil, fmt.Errorf("%s %s is no regular file, so what it allows is unknown", lineFile, where)
	}
	text, err := r.git.Blob(r.ctx, r.top, id)
	if err != nil {
		return nil, fmt.Errorf("%s %s cannot be read: %w", lineFile, where, gitrun.Bare(err))
	}
	list, err := parseLineEntries(text)
	if err != nil {
		return nil, fmt.Errorf("%s %s is refused: %w", lineFile, where, err)
	}
	return list, nil
}

// lineAllowed says whether the email check lets line pass in the file at path, and counts what it let pass.
type lineAllowed struct {
	sums map[lineEntry]lineSource
	r    *runner
}

// lineAllow is the lines the lists let pass the email check at the change c: the base ref's entries and the ones its
// head holds, the head's own among them shown in the report by their number in the pushed list. It is nil when no
// class of classes is the email class, so only the step that reads it reads the lists.
func (r *runner) lineAllow(classes []class, c change) (*lineAllowed, error) {
	if !slices.ContainsFunc(classes, func(k class) bool { return k.name == emailClass }) {
		return nil, nil
	}
	base, err := r.lineEntries()
	if err != nil {
		return nil, err
	}
	pushed, err := r.listAt(c.head, "in the pushed head")
	if err != nil {
		return nil, err
	}
	a := &lineAllowed{sums: map[lineEntry]lineSource{}, r: r}
	for i, e := range pushed {
		a.sums[e] = lineSource{i + 1, true}
	}
	for i, e := range base {
		a.sums[e] = lineSource{i + 1, false}
	}
	return a, nil
}

// passes is whether line, added to the file at path, is one an entry lists, and records the entry that let it.
func (a *lineAllowed) passes(path, line string) bool {
	if a == nil {
		return false
	}
	src, ok := a.sums[lineEntry{lineSum(line), path}]
	if !ok {
		return false
	}
	if a.r.lines.used == nil {
		a.r.lines.used = map[lineSource]int{}
	}
	a.r.lines.used[src]++
	return true
}

// lineNote names each entry that let a line pass the email check, and how many lines it let pass, or is "" when
// none did. Never a path and never a line's text: the entry's number alone.
func (r *runner) lineNote() string {
	if len(r.lines.used) == 0 {
		return ""
	}
	var parts []string
	for src, n := range r.lines.used {
		parts = append(parts, fmt.Sprintf("%v, %d lines", src, n))
	}
	slices.Sort(parts)
	return "; email check passed by " + lineFile + ": " + strings.Join(parts, "; ")
}
