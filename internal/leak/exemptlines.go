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
// Like exemptFile it is read from the base ref alone. An entry a push adds or changes in it allows nothing in that push:
// the push's text is checked as if the entry were not there, and the entry counts from the push after. The pushed list
// is still read, so one that cannot be read is refused before it can become the base ref's.
const lineFile = ".hatch-exempt-email"

// emailClass is the name, in patterns.json, of the class lineFile relaxes.
const emailClass = "email"

// lineEntry is one entry of lineFile.
type lineEntry struct {
	sum, path string
}

// lineSource says where an entry the run allowed a line by came from: its place in a report, never its path.
type lineSource struct {
	entry int
}

func (s lineSource) String() string {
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
		return nil, fmt.Errorf("%s: %w", lineFile, err)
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
	used map[lineSource]int // the lines each entry let pass in this change
	r    *runner
}

// lineAllow is the lines the lists let pass the email check at the change c: the base ref's entries alone. It is nil when no
// class of classes is the email class, so only the step that reads it reads the lists.
func (r *runner) lineAllow(classes []class, c change) (*lineAllowed, error) {
	if !slices.ContainsFunc(classes, func(k class) bool { return k.name == emailClass }) {
		return nil, nil
	}
	base, err := r.lineEntries()
	if err != nil {
		return nil, err
	}
	// The pushed list is read to refuse one that cannot be read, never to allow a line by it.
	// An older commit's list cannot become the base ref's.
	if !c.older {
		if _, err := r.listAt(c.head, "in the pushed head"); err != nil {
			return nil, err
		}
	}
	a := &lineAllowed{sums: map[lineEntry]lineSource{}, r: r}
	for i, e := range base {
		a.sums[e] = lineSource{i + 1}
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
	if a.used == nil {
		a.used = map[lineSource]int{}
	}
	a.used[src]++
	return true
}

// count adds what one change let pass to the step's count. A first push reads each line once, so the counts add up;
// another reads a line in its commit and again in the net diff, so the count is the most one change held.
func (a *lineAllowed) count() {
	if a == nil {
		return
	}
	for src, n := range a.used {
		if a.r.lines.used == nil {
			a.r.lines.used = map[lineSource]int{}
		}
		if a.r.first {
			a.r.lines.used[src] += n
		} else {
			a.r.lines.used[src] = max(a.r.lines.used[src], n)
		}
	}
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
