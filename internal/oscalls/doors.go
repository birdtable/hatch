package oscalls

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/modfile"

	"github.com/birdtable/hatch/internal/census"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/oscode/fall"
)

// repository is the work tree a module stands in, and the commit a list is held to.
type repository struct {
	git        gitrun.Git
	root, base string
}

// openRepository finds the work tree of dir.
func openRepository(ctx context.Context, dir string) (repository, error) {
	git, err := gitrun.Open(10*time.Second, gitrun.MaxListing)
	if err != nil {
		return repository{}, fmt.Errorf("git cannot be run: %w", err)
	}
	root, err := git.Top(ctx, dir)
	if err != nil {
		return repository{}, fmt.Errorf("%s is in no work tree: %w", dir, gitrun.Bare(err))
	}
	return repository{git: git, root: root}, nil
}

// now is a file of the work tree, named from its root; nil where there is none.
func (r repository) now(rel string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(rel)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s cannot be read: %w", rel, gitrun.Bare(err))
	}
	return data, nil
}

// was is the same file at the merge base.
func (r repository) was(ctx context.Context, rel string) ([]byte, error) {
	data, _, err := fall.At(ctx, r.git, r.root, r.base, rel)
	if err != nil {
		return nil, fmt.Errorf("%s at the merge base: %w", rel, err)
	}
	return data, nil
}

// census of an earlier Go release, as census.OfToolchain takes it.
type earlierCensus func(ctx context.Context, release string) (*census.Census, error)

// hold holds what f found to the project's list.
func hold(ctx context.Context, q Request, f *found, ds map[string]decision, own project, stderr io.Writer) (fall.Result, error) {
	r, err := openRepository(ctx, q.Dir)
	if err != nil {
		return fall.Result{}, err
	}
	if r.base, err = r.git.MergeBase(ctx, r.root, q.Base, "HEAD"); err != nil {
		return fall.Result{}, fmt.Errorf("no merge base of %s and HEAD to hold the list to (fetch it, or name another): %w", q.Base, err)
	}
	counts := map[fall.Key]int{}
	for k, n := range f.counts {
		counts[fall.Key{File: k.file, ID: k.id}] = n
	}
	doors, said, err := r.doors(ctx, q, f, own, stderr)
	if err != nil {
		return fall.Result{}, err
	}
	out, err := fall.Check(ctx, fall.Request{
		Dir: q.Dir, File: q.List, Base: q.Base, Write: q.Write, Found: counts,
		Judged: func(file string) bool { return f.judged[file] },
		Since: func(id string) string {
			p, _ := census.Split(id)
			return cmp.Or(ds[id].since, ds[p+".*"].since)
		},
		Doors: doors,
	})
	if err != nil {
		return fall.Result{}, fmt.Errorf("holding the list: %w", err)
	}
	out.Notes = append(said.Notes, out.Notes...)
	out.Problems = append(said.Problems, out.Problems...)
	return out, nil
}

// doors are the two of this half beside a move of the hatch pin: a ban the project adds, and a move of
// its Go version. said is what to say of the project's file.
func (r repository) doors(ctx context.Context, q Request, f *found, own project,
	stderr io.Writer,
) (out []fall.Door, said fall.Result, err error) {
	if q.Project != "" {
		var door fall.Door
		if door, said, err = r.projectDoor(ctx, q.Project, own, f.redAlready); err != nil {
			return nil, said, err
		}
		if door != nil {
			out = append(out, door)
		}
	}
	out, err = r.goDoor(ctx, q, f, out, stderr)
	return out, said, err
}

// projectDoor opens the list for what the project's file bans now and did not at the merge base,
// under the name it had there. It is nil, and red, where the file was moved and git does not say so.
func (r repository) projectDoor(ctx context.Context, rel string, own project,
	red func(k fall.Key) bool,
) (fall.Door, fall.Result, error) {
	var said fall.Result
	text, there, err := fall.Held(ctx, r.git, r.root, r.base, rel)
	if err != nil {
		return nil, said, fmt.Errorf("%s at the merge base: %w", rel, err)
	}
	if !there {
		lost, err := fall.Lost(ctx, r.git, r.root, r.base, isProject)
		if err != nil {
			return nil, said, fmt.Errorf("the project's file: %w", err)
		}
		if lost != "" {
			said.Problems = []string{fmt.Sprintf("%s is not at the merge base, and %s, which this change removes, reads as a project's file: move it with its bans, and change them in a later change", rel, lost)}
			return nil, said, nil
		}
		said.Notes = []string{rel + " is not at the merge base, so its bans are taken as new"}
	}
	before, err := parseProject(string(text))
	if err != nil {
		return nil, said, fmt.Errorf("%s at the merge base: %w", rel, err)
	}
	return own.door(before, red), said, nil
}

// goDoor adds to out the door of a move of the module's Go version.
func (r repository) goDoor(ctx context.Context, q Request, f *found, out []fall.Door,
	stderr io.Writer,
) ([]fall.Door, error) {
	dir, err := resolved(q.Dir)
	if err != nil {
		return nil, err
	}
	here, err := fromRepository(dir)
	if err != nil {
		return nil, fmt.Errorf("the module's folder from the root: %w", err)
	}
	mod := path.Join(here, "go.mod")
	was, err := r.was(ctx, mod)
	if err != nil {
		return nil, err
	}
	now, err := r.now(mod)
	if err != nil {
		return nil, err
	}
	before, after := goRelease(was), goRelease(now)
	if len(f.open) == 0 || before == "" || version.Compare(after, before) <= 0 {
		return out, nil
	}
	c, err := q.earlier(ctx, before)
	if err != nil {
		say(stderr, "calls: the census of %s cannot be taken, so the move to %s adds no line to the list: %v", before, after, err)
		return out, nil
	}
	return append(out, newInGo(c, f.open, f.version)), nil
}

// newInGo is open for an identifier with no decision that the census of the earlier Go did not hold.
func newInGo(earlier *census.Census, open map[string]string, release string) fall.Door {
	held := map[string]bool{}
	for _, id := range earlier.Differ {
		held[id.Name] = true
	}
	return func(k fall.Key) (string, bool) {
		return "undecided at " + release, open[k.ID] != "" && !held[k.ID]
	}
}

// goRelease is the Go release a go.mod asks for, "" where it names none: its toolchain line, else its
// go line.
func goRelease(data []byte) string {
	// Parse, not ParseLax: the lax one drops the toolchain line.
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return ""
	}
	switch {
	case f.Toolchain != nil:
		return f.Toolchain.Name
	case f.Go != nil:
		v := f.Go.Version
		// A go line with no patch names the release .0; go1.26 alone is no toolchain to ask for.
		if strings.Count(v, ".") == 1 && !strings.Contains(v, "rc") {
			v += ".0"
		}
		return "go" + v
	}
	return ""
}
