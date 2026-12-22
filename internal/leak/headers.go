package leak

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// header is one header of a stored commit: its name, its number among all the commit's headers from 1, and its
// text, which is the name's line and each line that continues it, without the space that marks a continuation.
type header struct {
	name   string
	number int
	text   string
}

// headers is every header of the commit obj past its leading tree and parent lines. Only a tree and parents written
// as git writes them, ahead of everything else, are left out: they hold an object's name and nothing more.
func headers(obj []byte) []header {
	head, _, _ := bytes.Cut(obj, []byte("\n\n"))
	var all []header
	for line := range strings.SplitSeq(strings.TrimSuffix(string(head), "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, " "); ok && len(all) > 0 {
			all[len(all)-1].text += "\n" + rest
			continue
		}
		name, _, _ := strings.Cut(line, " ")
		all = append(all, header{name, len(all) + 1, line})
	}
	skip := 0
	for ; skip < len(all); skip++ {
		want := "parent "
		if skip == 0 {
			want = "tree "
		}
		if id, ok := strings.CutPrefix(all[skip].text, want); !ok || !full(id) {
			break
		}
	}
	return all[skip:]
}

// headerWord is a header's name that can be printed as it is.
var headerWord = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)

// headerHits reads each header of the commit id, its stored bytes obj, against classes. read is what the log's own
// reading of the author and the committer already found, by header name: the stored line is read as well, since it
// can hold more than the name and the address, and what both find is said once.
func (r *runner) headerHits(classes []class, id string, obj []byte, read map[string]map[string]bool) ([]string, error) {
	var found []string
	seen := map[string]bool{}
	for _, h := range headers(obj) {
		hits, err := scan(classes, h.text)
		if err != nil {
			return nil, err
		}
		// Only a header with a hit is named, so only its name is asked about.
		if len(hits) == 0 {
			seen[h.name] = true
			continue
		}
		hide, err := r.hidden(h.name)
		if err != nil {
			return nil, err
		}
		place := h.name
		if hide || !headerWord.MatchString(h.name) {
			place = strconv.Itoa(h.number)
		}
		// The log reads the first line of a name only.
		var known map[string]bool
		if !seen[h.name] {
			known = read[h.name]
		}
		seen[h.name] = true
		for _, x := range hits {
			if x.line == 1 && known[x.cls.what] {
				continue
			}
			found = append(found, fmt.Sprintf("commit %s, header %s line %d: %s", id, place, x.line, x.cls.what))
		}
	}
	return found, nil
}

// commitObjects is the stored bytes of each commit of ids, in their order, read by cat-file --batch in as few runs as
// keep each under the output cap: the ids go on stdin, and no replace ref is followed. A commit git does not have,
// one past the cap and an answer short of what was asked are each an error.
func (r *runner) commitObjects(ids []string) ([][]byte, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	sizes, err := r.git.Sizes(r.ctx, r.top, ids)
	if err != nil {
		return nil, fmt.Errorf("the range's commits cannot be sized: %w", gitrun.Bare(err))
	}
	// What a batch prints for one object past its bytes: its id, its type, its size and two newlines.
	const around = 100
	objs := make([][]byte, 0, len(ids))
	for start := 0; start < len(ids); {
		end, total := start, int64(0)
		for end < len(ids) && total+sizes[ids[end]]+around <= int64(r.git.MaxOutput) {
			total += sizes[ids[end]] + around
			end++
		}
		if end == start {
			return nil, fmt.Errorf("commit %s is past the cap, so its headers cannot be read", ids[start])
		}
		res, err := r.git.RunInput(r.ctx, r.top, strings.NewReader(strings.Join(ids[start:end], "\n")+"\n"), "cat-file", "--batch")
		if err != nil {
			return nil, fmt.Errorf("the range's commits cannot be read: %w", gitrun.Bare(err))
		}
		if res.Code != 0 {
			return nil, fmt.Errorf("git cat-file --batch exited %d", res.Code)
		}
		got, err := batched(res.Stdout, ids[start:end])
		if err != nil {
			return nil, err
		}
		objs = append(objs, got...)
		start = end
	}
	return objs, nil
}

// batched reads what cat-file --batch printed for the commits of ids: for each, a line of its id, "commit" and its
// size, then its bytes and a newline, and nothing after the last.
func batched(out []byte, ids []string) ([][]byte, error) {
	short := errors.New("git cat-file --batch did not print the commits it was asked for")
	objs := make([][]byte, 0, len(ids))
	for _, id := range ids {
		line, rest, ok := bytes.Cut(out, []byte("\n"))
		num, is := strings.CutPrefix(string(line), id+" commit ")
		size, err := strconv.Atoi(num)
		if !ok || !is || err != nil || size < 0 || size >= len(rest) || rest[size] != '\n' {
			return nil, short
		}
		objs = append(objs, rest[:size])
		out = rest[size+1:]
	}
	if len(out) > 0 {
		return nil, short
	}
	return objs, nil
}
