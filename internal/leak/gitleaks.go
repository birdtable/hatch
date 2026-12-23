package leak

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/birdtable/go-proc/proc"
	"golang.org/x/mod/modfile"

	"github.com/birdtable/hatch/internal/built"
)

// scannerPin is what a gitleaks.mod says the scanner is: its tool's package, the module that holds it and the
// version required of it, with the h1: sum the go.sum beside it holds for that version, or "".
type scannerPin struct{ tool, module, version, sum string }

// readScannerPin reads the pin in the go.mod at path.
func readScannerPin(path string) (scannerPin, error) {
	text, err := os.ReadFile(path) //nolint:gosec // the pin this run wrote into its own folder
	if err != nil {
		return scannerPin{}, fmt.Errorf("the gitleaks pin cannot be read: %w", err)
	}
	f, err := modfile.Parse("gitleaks.mod", text, nil)
	if err != nil {
		return scannerPin{}, fmt.Errorf("the gitleaks pin cannot be read: %w", err)
	}
	var p scannerPin
	for _, t := range f.Tool {
		// The tool go runs as gitleaks: its last element, a major version aside.
		parts := strings.Split(t.Path, "/")
		last := parts[len(parts)-1]
		if len(parts) > 1 && len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == "" {
			last = parts[len(parts)-2]
		}
		if last == "gitleaks" {
			p.tool = t.Path
		}
	}
	for _, q := range f.Require {
		m := q.Mod.Path
		if (p.tool == m || strings.HasPrefix(p.tool, m+"/")) && len(m) > len(p.module) {
			p.module, p.version = m, q.Mod.Version
		}
	}
	if p.tool == "" || p.module == "" {
		return scannerPin{}, errors.New("the gitleaks pin names no gitleaks tool with a required module")
	}
	for _, rep := range f.Replace {
		if rep.Old.Path == p.module {
			return scannerPin{}, errors.New("the gitleaks pin replaces its module, so --gitleaks cannot be held to it")
		}
	}
	if p.sum, err = sumBeside(path, p.module, p.version); err != nil {
		return scannerPin{}, err
	}
	return p, nil
}

// sumBeside is the h1: sum the go.sum beside the go.mod at path holds for the module at version, or "".
func sumBeside(path, module, version string) (string, error) {
	sums, err := os.ReadFile(filepath.Join(filepath.Dir(path), "go.sum"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the gitleaks pin's sum cannot be read: %w", err)
	}
	for line := range strings.Lines(string(sums)) {
		if f := strings.Fields(line); len(f) == 3 && f[0] == module && f[1] == version {
			return f[2], nil
		}
	}
	return "", nil
}

// quoted is s, which a file that is not ours holds, cut and on one line.
func quoted(s string) string { return fmt.Sprintf("%q", s[:min(len(s), 100)]) }

// differs is how the program built as bi says is not the scanner p pins, or "".
func (p scannerPin) differs(bi *debug.BuildInfo) string {
	switch {
	case bi.Path != p.tool:
		return "the command " + quoted(bi.Path)
	case bi.Main.Path != p.module:
		return "the module " + quoted(bi.Main.Path)
	case bi.Main.Replace != nil:
		return "a replaced module"
	case bi.Main.Version == "":
		return "no version"
	case bi.Main.Version != p.version:
		return "version " + quoted(bi.Main.Version)
	case p.sum == "":
		return "no line for it in the pin's gitleaks.sum"
	case bi.Main.Sum == "":
		return "no sum in the program, as a local build has none"
	case bi.Main.Sum != p.sum:
		return "the sum " + quoted(bi.Main.Sum)
	}
	for _, d := range bi.Deps {
		if d.Replace != nil {
			return "a replaced dependency, " + quoted(d.Path)
		}
	}
	return ""
}

// startable is whether the file bin names is the one the system would start, where programs end in suffix: Windows
// starts name.exe for name.
func startable(suffix, bin string) bool {
	return suffix == "" || strings.EqualFold(filepath.Ext(bin), suffix)
}

// named is the program --gitleaks names, as an absolute path, once its build info says it is the scanner the go.mod
// at pinPath pins and no pushed commit tracks it. It is never run to find out, and nothing stands in for it.
func (r *runner) named(pinPath string) (string, error) {
	pin, err := readScannerPin(pinPath)
	if err != nil {
		return "", err
	}
	bin := r.gitleaksPath
	if !filepath.IsAbs(bin) {
		bin = filepath.Join(r.dir, bin)
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return "", fmt.Errorf("--gitleaks cannot be resolved: %w", err)
	}
	refused := func(found string) error {
		return fmt.Errorf("--gitleaks %q is refused: wanted %s of %s %s, found %s", r.gitleaksPath, pin.tool, pin.module, pin.version, found)
	}
	tracked, err := r.tracked(bin)
	if err != nil {
		return "", err
	}
	if tracked {
		return "", refused("a path the pushed commit tracks")
	}
	if !startable(filepath.Ext(proc.LocalFileName("gitleaks")), bin) {
		return "", refused("a name without .exe, for which Windows starts another file")
	}
	bi, err := built.Read(bin)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", refused("nothing there")
	case err != nil:
		return "", refused("no Go program that can be read")
	}
	if found := pin.differs(bi); found != "" {
		return "", refused(found)
	}
	return bin, nil
}

// tracked is whether a pushed commit holds any step on the way to bin: each folder and link as bin is spelled, and
// as each link leads, one at a time. A step is matched by its name, case not told apart, and by the file system's
// identity, since a file system can take two spellings that no rule here matches for one file.
func (r *runner) tracked(bin string) (bool, error) {
	steps, err := way(bin)
	if err != nil {
		return false, err
	}
	var rels []string
	var files []fs.FileInfo
	for _, p := range steps {
		rel, ok := below(r.top, p)
		if !ok {
			continue
		}
		rels = append(rels, rel)
		// A link is itself, not what it leads to.
		if fi, err := os.Lstat(p); err == nil {
			files = append(files, fi)
		}
	}
	if len(rels) == 0 {
		return false, nil
	}
	for _, head := range r.heads {
		out, err := r.git.Tree(r.ctx, r.top, head, "", true)
		if err != nil {
			return false, fmt.Errorf("the pushed commit's files cannot be listed: %w", inWords(err))
		}
		if holdsStep(out, r.top, rels, files) {
			return true, nil
		}
	}
	return false, nil
}

// maxLinks is how many links way follows before it gives the path up.
const maxLinks = 40

// way is every path the system goes through to open p, an absolute path: each folder, each link and what it leads
// to, and the file.
func way(p string) ([]string, error) {
	vol := filepath.VolumeName(p)
	at := vol + string(filepath.Separator)
	rest := strings.Split(filepath.ToSlash(p[len(vol):]), "/")
	var steps []string
	for links := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, name)
		steps = append(steps, next)
		to, err := os.Readlink(next)
		if err != nil { // not a link, or not there
			at = next
			continue
		}
		if links++; links > maxLinks {
			return nil, errors.New("--gitleaks leads through too many links")
		}
		switch v := filepath.VolumeName(to); {
		case v != "" || filepath.IsAbs(to):
			at, to = v+string(filepath.Separator), to[len(v):]
		case strings.HasPrefix(filepath.ToSlash(to), "/"):
			// Windows reads a target with a root and no drive from the root of the drive it is on.
			at = filepath.VolumeName(at) + string(filepath.Separator)
		}
		rest = append(strings.Split(filepath.ToSlash(to), "/"), rest...)
	}
	return steps, nil
}

// holdsStep is whether an entry of the ls-tree listing, which names files, links and submodules and no folder, is one
// of rels by name or one of files by identity in the work tree at top.
func holdsStep(listing, top string, rels []string, files []fs.FileInfo) bool {
	for entry := range strings.SplitSeq(listing, "\x00") {
		_, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		if slices.ContainsFunc(rels, func(rel string) bool { return strings.EqualFold(rel, name) }) {
			return true
		}
		fi, err := os.Lstat(filepath.Join(top, filepath.FromSlash(name)))
		if err == nil && slices.ContainsFunc(files, func(f fs.FileInfo) bool { return os.SameFile(fi, f) }) {
			return true
		}
	}
	return false
}

// below is p as a slash path below top, when a folder above p is top by the file system's identity.
func below(top, p string) (string, bool) {
	at, err := os.Stat(top)
	if err != nil {
		return "", false
	}
	rel := ""
	for d := p; filepath.Dir(d) != d; d = filepath.Dir(d) {
		rel = strings.TrimSuffix(filepath.Base(d)+"/"+rel, "/")
		if fi, err := os.Stat(filepath.Dir(d)); err == nil && os.SameFile(fi, at) {
			return rel, true
		}
	}
	return "", false
}
