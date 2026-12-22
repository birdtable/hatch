package leak

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/birdtable/hatch/internal/built"
)

// scannerPin is what a gitleaks.mod says the scanner is: its tool's package, the module that holds it and the
// version required of it.
type scannerPin struct{ tool, module, version string }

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
	return p, nil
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
	}
	return ""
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

// tracked is whether a pushed commit holds bin, or a link or submodule on the way to it: as bin is spelled, and as
// its links lead. Case is not told apart, as some file systems do not.
func (r *runner) tracked(bin string) (bool, error) {
	paths := []string{bin}
	if to, err := filepath.EvalSymlinks(bin); err == nil {
		paths = append(paths, to)
	}
	var rels []string
	for _, p := range paths {
		if rel, ok := below(r.top, p); ok {
			rels = append(rels, rel)
		}
	}
	if len(rels) == 0 {
		return false, nil
	}
	for _, head := range r.heads {
		out, err := r.git.Tree(r.ctx, r.top, head, "", true)
		if err != nil {
			return false, fmt.Errorf("the pushed commit's files cannot be listed: %w", err)
		}
		if holdsAny(out, rels) {
			return true, nil
		}
	}
	return false, nil
}

// holdsAny is whether the ls-tree listing names one of rels, or an entry that is not a folder on the way to one.
func holdsAny(listing string, rels []string) bool {
	for entry := range strings.SplitSeq(listing, "\x00") {
		_, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		for _, rel := range rels {
			if len(rel) >= len(name) && strings.EqualFold(rel[:len(name)], name) && (len(rel) == len(name) || rel[len(name)] == '/') {
				return true
			}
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
