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
	"slices"
	"strings"
	"unicode"

	"github.com/birdtable/go-proc/proc"
	"golang.org/x/mod/semver"

	"github.com/birdtable/hatch/internal/built"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/shim"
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

// worktreeHatchSince is the first release whose pre-push knows the setting: arm takes it for no older hatch. It is
// the tag this ships in.
const worktreeHatchSince = "v0.23.0"

// worktreeSince is worktreeHatchSince.
var worktreeSince = worktreeHatchSince //nolint:gochecknoglobals // a test raises it, as it can build no older hatch

// tooOld is why a hatch at version cannot hold a worktree's hatch to anything, or "".
func tooOld(version string) string {
	switch {
	case !semver.IsValid(version):
		return "names no version"
	case semver.Compare(version, worktreeSince) < 0:
		return fmt.Sprintf("is %s, from before %s, the first that looks at it", version, worktreeSince)
	}
	return ""
}

// builtVersion is the version the hatch among built, the files arm installs, names of its module.
func builtVersion(built []hookFile) string {
	for _, f := range built {
		if f.name != binaryName() {
			continue
		}
		if bi, err := buildinfo.Read(bytes.NewReader(f.body)); err == nil {
			return bi.Main.Version
		}
	}
	return ""
}

// isShim is whether the ref's pre-push, among files, is the library shim, which runs the checkout's own pin.
func isShim(files []hookFile) bool {
	return slices.ContainsFunc(files, func(f hookFile) bool { return f.name == "pre-push" && string(f.body) == shim.Text })
}

// isRunning is whether the program at path is the one running.
func isRunning(path string) bool {
	self, err := runningProgram()
	if err != nil {
		return false
	}
	a, errA := os.Stat(self)
	b, errB := os.Stat(path) //nolint:gosec // the install's own file, only looked at
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// runningProgram is os.Executable.
var runningProgram = os.Executable //nolint:gochecknoglobals // an in-process test is not the installed program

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
	// The bar is this hatch's own version, so it has to be the one arm installed: a hook line that starts the
	// worktree's pin would hold the worktree to itself.
	if !isRunning(filepath.Join(installed, binaryName())) {
		return errors.New("with a worktree hatch set, the push is checked by the hatch installed beside the hook alone, and this is not it: the ref's pre-push must start that one, as hatch's own hooks/pre-push does")
	}
	// The built-in check runs this hatch alone, so no task of it runs a hatch of the worktree's to look at.
	if h.c.builtin {
		return nil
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
