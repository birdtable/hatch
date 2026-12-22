package hook

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"unicode"

	"github.com/birdtable/go-proc/proc"
	"golang.org/x/mod/semver"

	"github.com/birdtable/hatch/internal/built"
	"github.com/birdtable/hatch/internal/gitrun"
)

// worktreeName is the file of the install that records --worktree-hatch: its path on the first line, the words
// of a refusal on the second. It is read from the install alone, never from a tree, so no pushed branch turns
// the check off or points it elsewhere.
const worktreeName = "hatch.worktree"

// defaultRemedy is what a refusal says to do when arm was given no words.
const defaultRemedy = "update this worktree's hatch, then push again"

// worktreeHatch is the recorded setting; an empty path is off.
type worktreeHatch struct{ path, remedy string }

func (w worktreeHatch) file() hookFile {
	return hookFile{name: worktreeName, body: []byte(w.path + "\n" + w.remedy + "\n")}
}

// newWorktreeHatch is the setting the two flags give. An empty path is off, and takes no words.
func newWorktreeHatch(p, remedy string) (worktreeHatch, error) {
	switch {
	case p == "" && remedy != "":
		return worktreeHatch{}, errors.New("--worktree-hatch-remedy goes with --worktree-hatch <path>")
	case p == "":
		return worktreeHatch{}, nil
	case !local(p) || p == "." || strings.ContainsFunc(p, unicode.IsControl):
		return worktreeHatch{}, errors.New("--worktree-hatch is a program from the top of the worktree: relative and clean, with / and no .. in it")
	case strings.ContainsFunc(remedy, unicode.IsControl):
		return worktreeHatch{}, errors.New("--worktree-hatch-remedy is one line")
	case remedy == "":
		remedy = defaultRemedy
	}
	return worktreeHatch{path: p, remedy: remedy}, nil
}

// readWorktreeHatch is the setting the install at installed records, off when it records none.
func readWorktreeHatch(installed string) (worktreeHatch, error) {
	body, err := os.ReadFile(filepath.Join(installed, worktreeName)) //nolint:gosec // a fixed name in the install folder
	if errors.Is(err, fs.ErrNotExist) {
		return worktreeHatch{}, nil
	}
	if err != nil {
		return worktreeHatch{}, fmt.Errorf("read the worktree hatch setting: %w", err)
	}
	p, rest, _ := strings.Cut(string(body), "\n")
	w, err := newWorktreeHatch(p, strings.TrimSuffix(rest, "\n"))
	if err != nil || w.path == "" {
		return worktreeHatch{}, fmt.Errorf("%s/%s does not hold a setting: run hatch hook arm --worktree-hatch again", filepath.ToSlash(installed), worktreeName)
	}
	return w, nil
}

// versioned is whether the hatch among built, the files arm installs, names a version of its module.
func versioned(built []hookFile) bool {
	for _, f := range built {
		if f.name != binaryName() {
			continue
		}
		bi, err := buildinfo.Read(bytes.NewReader(f.body))
		return err == nil && semver.IsValid(bi.Main.Version)
	}
	return false
}

// readBuild is built.Read; a test sets it to say what a file was built from.
var readBuild = built.Read //nolint:gochecknoglobals // a test reads a build no test can make

// oldWorktreeHatch is why the push is refused for the worktree's own hatch, or nil: with the setting on, that
// program must not be older than this hatch, which the clone was armed with. It is read, never run.
func (h *hook) oldWorktreeHatch(ctx context.Context) error {
	common, err := h.git.Read(ctx, h.top, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, gitrun.Expr)
	if err != nil {
		return fmt.Errorf("git cannot name the clone's git dir: %w", err)
	}
	installed := filepath.Join(filepath.FromSlash(strings.TrimSpace(common)), installName)
	w, err := readWorktreeHatch(installed)
	if err != nil || w.path == "" {
		return err
	}
	armed := selfVersion()
	if armed == "" {
		return errors.New("the hatch running this check names no version, so no worktree hatch can be held to it: arm with a release")
	}
	at := filepath.Join(h.top, filepath.FromSlash(w.path))
	// Where programs carry a suffix, the suffixed file is the one a task would run.
	if suffixed := filepath.Join(filepath.Dir(at), proc.LocalFileName(filepath.Base(at))); suffixed != at {
		if _, err := os.Stat(suffixed); err == nil { //nolint:gosec // only looked at, never run
			at = suffixed
		}
	}
	bi, err := readBuild(at)
	var what string
	switch {
	case errors.Is(err, fs.ErrNotExist):
		what = "not there"
	case err != nil:
		what = "not a Go program that can be read"
	default:
		what = behind(bi, armed)
	}
	if what == "" {
		return nil
	}
	return fmt.Errorf("this worktree's hatch, %s, is %s, and this push is checked by hatch %s: %s", w.path, what, armed, w.remedy)
}

// behind is what is wrong with a worktree's hatch built as bi says, or "": it passes as a release no older than
// armed, this hatch's version, by semver.
func behind(bi *debug.BuildInfo, armed string) string {
	v := bi.Main.Version
	switch {
	case bi.Main.Path != hatchModule:
		// The file is not ours: its module's name is quoted, so it stays on one line, and cut.
		return fmt.Sprintf("another program (module %q)", bi.Main.Path[:min(len(bi.Main.Path), 100)])
	case bi.Main.Replace != nil:
		return "built from a replaced module"
	case !semver.IsValid(v) || semver.Prerelease(v) != "" || semver.Build(v) != "":
		return "a local build, which names no version"
	case semver.Compare(v, armed) < 0:
		return "hatch " + v + ", which is older"
	}
	return ""
}
