package fall

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/birdtable/go-files/write"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/shim"
)

// A Request is one half's list and what it found.
type Request struct {
	Dir    string // a folder of the work tree
	File   string // the list, from the root; "" spares nothing
	Base   string // the list is held to its text at the merge base of this and HEAD
	Write  string // when set, the list is rewritten first; the reason for each line of a first list
	Found  map[Key]int
	Judged func(file string) bool // whether the run read the file; nil is every file
	Since  func(id string) string // the hatch release an id came in, "" for one that was always there
	Doors  []Door                 // the half's own, beside the one for a move of the hatch pin
}

// A Result is what the list says of what was found.
type Result struct {
	Spared   map[Key]bool // the keys whose hits are not to be reported
	Problems []string     // each is red
	Notes    []string
}

type repo struct {
	git  gitrun.Git
	root string
}

func open(ctx context.Context, dir string) (repo, error) {
	git, err := gitrun.Open(10*time.Second, gitrun.MaxListing)
	if err != nil {
		return repo{}, fmt.Errorf("git cannot be run: %w", err)
	}
	root, err := git.Top(ctx, dir)
	if err != nil {
		return repo{}, fmt.Errorf("%s is in no work tree: %w", dir, gitrun.Bare(err))
	}
	return repo{git, root}, nil
}

// read is a list file of the work tree; there is false where there is none.
func (r repo) read(rel string) (l List, there bool, err error) {
	data, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return List{}, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("the list %s cannot be read: %w", rel, gitrun.Bare(err))
	}
	l, err = Parse(data)
	return l, true, err
}

// At is the text of rel, a path from the root, at the commit rev. there is false only where git has
// answered that rev holds no such path: any failure is an error.
func At(ctx context.Context, git gitrun.Git, root, rev, rel string) (text []byte, there bool, err error) {
	// git reads the path as written, so one that is not clean would name nothing and read as absent.
	if rel != path.Clean(rel) || strings.Contains(rel, `\`) || !filepath.IsLocal(filepath.FromSlash(rel)) || rel == "." {
		return nil, false, fmt.Errorf("%s is not a clean path from the root, with /", rel)
	}
	entry, err := git.Tree(ctx, root, rev, rel, false)
	if err != nil {
		return nil, false, fmt.Errorf("%s at the merge base cannot be looked for: %w", rel, err)
	}
	if entry == "" {
		return nil, false, otherCase(ctx, git, root, rev, rel)
	}
	s, err := git.Blob(ctx, root, rev+":"+rel)
	if err != nil {
		return nil, false, fmt.Errorf("%s at the merge base cannot be read: %w", rel, err)
	}
	return []byte(s), true, nil
}

// otherCase refuses a path git spells in another case: macOS and Windows would open the file, and it
// would read as one that was not there.
func otherCase(ctx context.Context, git gitrun.Git, root, rev, rel string) error {
	all, err := git.Tree(ctx, root, rev, "", true)
	if err != nil {
		return fmt.Errorf("%s at the merge base cannot be looked for: %w", rel, err)
	}
	for e := range strings.SplitSeq(all, "\x00") {
		if _, p, ok := strings.Cut(e, "\t"); ok && strings.EqualFold(p, rel) {
			return fmt.Errorf("%s is %s at the merge base: write the path as git spells it", rel, p)
		}
	}
	return nil
}

// Held is At, under the name rel had at rev where the change since renamed it: a file held to what
// it was is not taken for new because it was renamed.
func Held(ctx context.Context, git gitrun.Git, root, rev, rel string) (text []byte, there bool, err error) {
	c, err := repo{git, root}.changes(ctx, rev)
	if err != nil {
		return nil, false, err
	}
	return At(ctx, git, root, rev, cmp.Or(c.Moved[rel], rel))
}

// Lost is a file the change since rev removed or moved whose text at rev reads says is one, "" where
// there is none. Git pairs a moved file with its old name only where enough of it stayed, and it may
// pair one while a fuller one is written beside it.
func Lost(ctx context.Context, git gitrun.Git, root, rev string, reads func([]byte) bool) (string, error) {
	c, err := repo{git, root}.changes(ctx, rev)
	if err != nil {
		return "", err
	}
	for _, rel := range slices.Concat(c.Gone, slices.Sorted(maps.Values(c.Moved))) {
		text, there, err := At(ctx, git, root, rev, rel)
		if err != nil {
			return "", err
		}
		if there && reads(text) {
			return rel, nil
		}
	}
	return "", nil
}

// isList is whether text is a list with a line.
func isList(text []byte) bool {
	l, err := Parse(text)
	return err == nil && len(l) > 0
}

// changes are the files moved and added from rev to the index, which holds the files a half reads. No
// verb of go-gitrun pairs a moved file with its old path, so this is diff-index run as it stands.
func (r repo) changes(ctx context.Context, rev string) (Changes, error) {
	res, err := r.git.Run(ctx, r.root, "diff-index", "--cached", "--no-ext-diff", "--no-textconv", "--name-status", "-z", "-M", "--end-of-options", rev, "--")
	if err == nil && res.Code != 0 {
		err = fmt.Errorf("git diff-index exited %d", res.Code)
	}
	if err != nil {
		return Changes{}, fmt.Errorf("the moved files cannot be listed: %w", err)
	}
	return parseChanges(string(res.Stdout)), nil
}

// parseChanges reads git's name-status entries: a status and a name, and two names for a move.
func parseChanges(out string) Changes {
	c := Changes{Moved: map[string]string{}}
	parts := strings.Split(out, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		switch status := parts[i]; {
		case strings.HasPrefix(status, "R") && i+2 < len(parts):
			c.Moved[parts[i+2]] = parts[i+1]
			i++
		case status == "A":
			c.Added = append(c.Added, parts[i+1])
		case status == "D":
			c.Gone = append(c.Gone, parts[i+1])
		}
	}
	return c
}

// goPin is the modfile a project with no shim.PinPath pins hatch in.
const goPin = "tools/go.mod"

// A hatchPin is the version of hatch one side's modfile pins, or why it pins none.
type hatchPin struct{ version, none string }

func (p hatchPin) String() string { return cmp.Or(p.version, "no pin ("+p.none+")") }

// readPin reads the pin of a modfile. A replace of hatch is no pin, as what runs is then not the
// version required. Parse, not ParseLax: the lax one drops replace lines.
func readPin(file string, data []byte, there bool) hatchPin {
	if !there {
		return hatchPin{none: "the file is not there"}
	}
	f, err := modfile.Parse(file, data, nil)
	if err != nil {
		return hatchPin{none: "it cannot be read as a go.mod file"}
	}
	const hatch = "github.com/birdtable/hatch"
	for _, r := range f.Replace {
		if r.Old.Path == hatch {
			return hatchPin{none: "it replaces hatch"}
		}
	}
	for _, m := range f.Require {
		if m.Mod.Path == hatch {
			return hatchPin{version: m.Mod.Version}
		}
	}
	return hatchPin{none: "it requires no hatch"}
}

// pins reads the hatch pin at rev and now, from one file for both: shim.PinPath where it is there on
// either side, else goPin. So a change that adds, removes or moves either file has no pin on one side.
func (r repo) pins(ctx context.Context, rev string) (file string, was, now hatchPin, err error) {
	for _, file = range []string{shim.PinPath, goPin} {
		before, had, err := At(ctx, r.git, r.root, rev, file)
		if err != nil {
			return "", hatchPin{}, hatchPin{}, err
		}
		after, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(file)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", hatchPin{}, hatchPin{}, fmt.Errorf("%s cannot be read: %w", file, gitrun.Bare(err))
		}
		has := err == nil
		was, now = readPin(file, before, had), readPin(file, after, has)
		if had || has {
			return file, was, now, nil
		}
	}
	return goPin, was, now, nil
}

// pinDoor is open, in a change that moves the hatch pin up, for the ids that came in after the
// release pinned before it.
func pinDoor(was, now string, since func(string) string) Door {
	moved := was != "" && now != "" && semver.Compare(now, was) > 0
	return func(k Key) (string, bool) {
		if !moved || since == nil {
			return "", false
		}
		v := since(k.ID)
		return "found by hatch " + v, v != "" && semver.Compare(v, was) > 0
	}
}

// A held is the list at the merge base, and what opens it.
type held struct {
	list    List
	there   bool
	changes Changes
	doors   []Door
	lost    string // a list that is gone, where none is under this one's name
	pinned  string // where the hatch pin was read and what it was, said when a line is refused
}

func (r repo) held(ctx context.Context, q Request) (held, error) {
	mb, err := r.git.MergeBase(ctx, r.root, q.Base, "HEAD")
	if err != nil {
		return held{}, fmt.Errorf("no merge base of %s and HEAD to hold the list to (fetch it, or name another): %w", q.Base, err)
	}
	h := held{list: List{}, doors: q.Doors}
	if h.changes, err = r.changes(ctx, mb); err != nil {
		return held{}, err
	}
	// A renamed list is held to what it held, or a rename would take any list whole.
	text, there, err := At(ctx, r.git, r.root, mb, cmp.Or(h.changes.Moved[q.File], q.File))
	if err != nil {
		return held{}, err
	}
	if h.there = there; there {
		if h.list, err = Parse(text); err != nil {
			return held{}, fmt.Errorf("at the merge base, %w", err)
		}
	}
	if !there {
		if h.lost, err = Lost(ctx, r.git, r.root, mb, isList); err != nil {
			return held{}, err
		}
	}
	file, was, now, err := r.pins(ctx, mb)
	if err != nil {
		return held{}, err
	}
	h.doors = append(h.doors, pinDoor(was.version, now.version, q.Since))
	h.pinned = fmt.Sprintf("the hatch pin, whose move up lets a list take the lines of new ids, is read from %s: %s at the merge base, %s now", file, was, now)
	return h, nil
}

// judged counts a file that is gone as judged: its lines hold nothing.
func (r repo) judged(read func(string) bool) func(string) bool {
	return func(file string) bool {
		if read == nil || read(file) {
			return true
		}
		_, err := os.Lstat(filepath.Join(r.root, filepath.FromSlash(file)))
		return errors.Is(err, fs.ErrNotExist)
	}
}

// byHand says of each new file that was left with no line that a rewrite adds none: a file split off
// another takes its lines from that one, and which one is for its writer to say.
func byHand(list List, found map[Key]int, added []string) []string {
	var out []string
	for _, f := range added {
		for k := range found {
			if _, ok := list[k]; !ok && k.File == f {
				out = append(out, f+" is new, and a rewrite adds it no line: where it is split off another file, write its lines by hand")
				break
			}
		}
	}
	return out
}

// Check holds what was found to the list: exact counts, and nothing more than the merge base had. A
// merge base with no list takes the first one whole.
func Check(ctx context.Context, q Request) (Result, error) {
	if q.File == "" {
		return Result{Spared: map[Key]bool{}}, nil
	}
	r, err := open(ctx, q.Dir)
	if err != nil {
		return Result{}, err
	}
	list, there, err := r.read(q.File)
	if err != nil {
		return Result{}, err
	}
	h, err := r.held(ctx, q)
	if err != nil {
		return Result{}, err
	}
	if h.lost != "" {
		return Result{Spared: map[Key]bool{}, Problems: []string{fmt.Sprintf(
			"%s is not at the merge base, and %s, which this change removes or moves, reads as a list: move it with its lines, and change them in a later change", q.File, h.lost)}}, nil
	}
	judged := r.judged(q.Judged)
	if q.Write != "" {
		old, first := list, ""
		switch {
		case !there && h.there:
			old = h.list
		case !h.there && !there:
			first = q.Write
		}
		list = old.Rewrite(q.Found, judged, h.changes.Moved, first, h.doors...)
		full := filepath.Join(r.root, filepath.FromSlash(q.File))
		if err := write.File(full, list.Format(), write.Shared()); err != nil {
			return Result{}, fmt.Errorf("the list %s cannot be written: %w", q.File, gitrun.Bare(err))
		}
	} else if !there {
		return Result{}, fmt.Errorf("the list %s is not there", q.File)
	}
	var out Result
	out.Spared, out.Problems = list.Hold(q.Found, judged)
	if q.Write != "" {
		out.Notes = append(out.Notes, byHand(list, q.Found, h.changes.Added)...)
	}
	if h.there {
		if grown := Grown(list, h.list, h.changes, h.doors...); len(grown) > 0 {
			out.Problems = append(out.Problems, grown...)
			out.Notes = append(out.Notes, h.pinned)
		}
	} else {
		out.Notes = append(out.Notes, q.File+" is not at the merge base, so it is taken whole")
	}
	return out, nil
}
