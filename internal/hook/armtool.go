package hook

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	gg "github.com/birdtable/go-gitrun/gitrun"
	"golang.org/x/mod/modfile"
)

// pinName is the file of the install that records which hatch it holds when that hatch is not a build of the
// ref's own cmd/hatch: the pin of the library's modfile, or the program found on PATH. hatch.sha is the record of
// a build of cmd/hatch alone, so a record of one source never answers for another.
const pinName = "hatch.pin"

// defaultTool is the modfile a library pins hatch in.
const defaultTool = "tools/hatch.mod"

// hatchModule is the module whose cmd/hatch is the check.
const hatchModule = "github.com/birdtable/hatch"

// source is where the install's hatch comes from. It is read from the ref's commit and never the work tree, and
// never from a build of a branch.
type source int

const (
	// fromRef builds cmd/hatch of the ref's commit: hatch's own clone.
	fromRef source = iota
	// fromPin builds the hatch a modfile of the ref's commit pins, from that file and its sum file alone.
	fromPin
	// fromPath copies the hatch found on PATH: the ref's commit holds neither.
	fromPath
)

// pin is the two files a library pins hatch by, as the ref's commit holds them.
type pin struct {
	modPath string
	mod     []byte
	sum     []byte
	version string // the hatch version the modfile requires
}

// line is the record of the pin: the hash of each file, and the version, one line. The key is the two files and
// nothing else, so a push whose origin/main did not change the pin never builds.
func (p pin) line() string {
	return fmt.Sprintf("mod %x %x %s\n", sha256.Sum256(p.mod), sha256.Sum256(p.sum), p.version)
}

// choose reads which source the ref's commit gives the install's hatch: its own cmd/hatch, else the modfile --tool
// names (tools/hatch.mod by default), else the hatch on PATH. --tool and a cmd/hatch together are an error: one
// source each.
func (a *arming) choose(ctx context.Context) error {
	_, _, own, err := a.entry(ctx, "cmd/hatch")
	if err != nil {
		return err
	}
	if own {
		if a.tool != "" {
			return fmt.Errorf("--tool names a pinned hatch, and %s holds cmd/hatch, which arm builds: give one source", a.from)
		}
		a.src = fromRef
		return nil
	}
	modPath := a.tool
	if modPath == "" {
		modPath = defaultTool
	}
	_, _, pinned, err := a.entry(ctx, modPath)
	if err != nil {
		return err
	}
	if !pinned {
		if a.tool != "" {
			return fmt.Errorf("%s holds no %s", a.from, modPath)
		}
		a.src = fromPath
		return nil
	}
	a.src = fromPin
	a.pin, err = a.loadPin(ctx, modPath)
	return err
}

// entry is the mode and object of the path in the ref's commit, and whether it is there.
func (a *arming) entry(ctx context.Context, p string) (mode, oid string, found bool, err error) {
	listing, err := a.git.Tree(ctx, a.top, a.commit, p, false)
	if ex, exited := errors.AsType[*gg.Exited](err); exited {
		return "", "", false, fmt.Errorf("git ls-tree of %s in %s exited %d: %s", p, a.from, ex.Code, strings.TrimSpace(string(ex.Stderr)))
	} else if err != nil {
		return "", "", false, err
	}
	out := strings.TrimRight(listing, "\x00")
	if out == "" {
		return "", "", false, nil
	}
	meta, _, ok := strings.Cut(out, "\t")
	fields := strings.Fields(meta)
	if !ok || len(fields) != 3 {
		return "", "", false, fmt.Errorf("git ls-tree gave %q", out)
	}
	return fields[0], fields[2], true, nil
}

// file is the bytes of a regular file of the ref's commit, from git's objects: a link, a folder, a submodule and a
// file that is not there are each an error.
func (a *arming) file(ctx context.Context, p string) ([]byte, error) {
	mode, oid, found, err := a.entry(ctx, p)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%s holds no %s", a.from, p)
	}
	if mode != "100644" && mode != "100755" {
		return nil, fmt.Errorf("%s of %s is committed with mode %s: a link, a folder or a submodule, and a pin is read from files alone", p, a.from, mode)
	}
	blob, err := a.git.Blob(ctx, a.top, oid)
	if ex, exited := errors.AsType[*gg.Exited](err); exited {
		return nil, fmt.Errorf("git cat-file of %s exited %d: %s", p, ex.Code, strings.TrimSpace(string(ex.Stderr)))
	} else if err != nil {
		return nil, err
	}
	return []byte(blob), nil
}

// loadPin reads the modfile and its sum file (the name with .mod swapped for .sum) from the ref's commit and
// refuses a modfile that is not a pin of hatch by version.
func (a *arming) loadPin(ctx context.Context, modPath string) (pin, error) {
	mod, err := a.file(ctx, modPath)
	if err != nil {
		return pin{}, err
	}
	sum, err := a.file(ctx, strings.TrimSuffix(modPath, ".mod")+".sum")
	if err != nil {
		return pin{}, err
	}
	version, err := pinnedVersion(modPath, mod)
	if err != nil {
		return pin{}, err
	}
	return pin{modPath: modPath, mod: mod, sum: sum, version: version}, nil
}

// pinnedVersion is the version of hatch the modfile requires. A replace is refused, of a path or a version: a pin
// is a version go.sum holds, not a place; so is a toolchain line, which asks go to fetch another go.
func pinnedVersion(name string, body []byte) (string, error) {
	f, err := modfile.Parse(name, body, nil)
	if err != nil {
		return "", fmt.Errorf("%s cannot be read: %w", name, err)
	}
	if len(f.Replace) > 0 {
		return "", fmt.Errorf("%s holds a replace: a pin is a version, not a path", name)
	}
	if f.Toolchain != nil {
		return "", fmt.Errorf("%s holds a toolchain line, which asks go to fetch another go: arm builds with the go on PATH", name)
	}
	for _, r := range f.Require {
		if r.Mod.Path == hatchModule {
			return r.Mod.Version, nil
		}
	}
	return "", fmt.Errorf("%s does not require %s", name, hatchModule)
}

// buildPinned builds cmd/hatch of the hatch module as the pin's two files give it, in a fresh folder holding those
// files as go.mod and go.sum and nothing else. go.sum is the only trust root: a module it lacks, or a hash that
// differs, is go's own refusal. When the install already holds the build of this pin, it is kept.
func (a *arming) buildPinned(ctx context.Context) ([]hookFile, error) {
	record := hookFile{name: pinName, body: []byte(a.pin.line())}
	if body, ok := a.keptBuild(a.pin.line()); ok {
		return []hookFile{{name: binaryName(), exec: true, body: body}, record}, nil
	}
	dir, err := os.MkdirTemp("", "hatch-pin-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := errors.Join(
		os.WriteFile(filepath.Join(dir, "go.mod"), a.pin.mod, 0o600),
		os.WriteFile(filepath.Join(dir, "go.sum"), a.pin.sum, 0o600),
	); err != nil {
		return nil, err
	}
	env, err := allowed(ctx, a.environ, a.keptCache(ctx, a.environ))
	if err != nil {
		return nil, err
	}
	env = append(env, "GOWORK=off", "GOTOOLCHAIN=local")
	if proxy := valueOf(a.environ, "GOPROXY"); proxy != "" {
		env = append(env, "GOPROXY="+proxy)
	}
	env = withGoFlag(env, "-mod=readonly", foldEnvNames)
	out := filepath.Join(dir, "armed-out", binaryName())
	body, err := a.goBuild(ctx, dir, env, out, hatchModule+"/cmd/hatch")
	if err != nil {
		return nil, fmt.Errorf("go build of %s/cmd/hatch as %s pins it: %w", hatchModule, a.pin.modPath, err)
	}
	return []hookFile{{name: binaryName(), exec: true, body: body}, record}, nil
}

// keptBuild is the installed program when the install's record is line and the program is a regular program.
func (a *arming) keptBuild(line string) ([]byte, bool) {
	rec, err := os.ReadFile(filepath.Join(a.installed, pinName))
	if err != nil || string(rec) != line {
		return nil, false
	}
	p := filepath.Join(a.installed, binaryName())
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || runsByMode() && fi.Mode().Perm()&0o100 == 0 {
		return nil, false
	}
	body, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	return body, true
}

// buildPath copies the hatch found on PATH into the install and records its sha256: the ref's commit pins none.
func (a *arming) buildPath(ctx context.Context) ([]hookFile, error) {
	p, err := find("", "hatch", a.environ)
	if err != nil {
		return nil, fmt.Errorf("%s holds neither cmd/hatch nor %s, and %w", a.from, defaultTool, err)
	}
	body, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return []hookFile{
		{name: binaryName(), exec: true, body: body},
		{name: pinName, body: []byte(fmt.Sprintf("path %x\n", sha256.Sum256(body)))},
	}, nil
}

// pinnedHatch is why the install's hatch is not the pin's, or "". The pin is read from the ref's commit now, so a
// main that moved the pin makes the install stale.
func (a *arming) pinnedHatch(at string) string {
	recorded, err := os.ReadFile(filepath.Join(a.installed, pinName))
	if err != nil {
		return fmt.Sprintf("%s/%s is not there, so no hatch was built from %s of %s: run hatch hook arm", at, pinName, a.pin.modPath, a.from)
	}
	if string(recorded) != a.pin.line() {
		return fmt.Sprintf("%s/%s records %q, and %s of %s pins %q: run hatch hook arm", at, pinName, strings.TrimSpace(string(recorded)), a.pin.modPath, a.from, strings.TrimSpace(a.pin.line()))
	}
	return a.programOrNot(at)
}

// pathHatch is why the install's hatch is not the one it recorded, or "": a ref that pins none has no hatch to
// compare it to, so armed proves the install whole, and says so.
func (a *arming) pathHatch(at string) string {
	recorded, err := os.ReadFile(filepath.Join(a.installed, pinName))
	if err != nil {
		return fmt.Sprintf("%s/%s is not there, so the hatch installed is not known: run hatch hook arm", at, pinName)
	}
	want, ok := strings.CutPrefix(strings.TrimSpace(string(recorded)), "path ")
	if !ok {
		return fmt.Sprintf("%s/%s records %q, and %s holds neither cmd/hatch nor a pin, so the hatch comes from PATH: run hatch hook arm", at, pinName, strings.TrimSpace(string(recorded)), a.from)
	}
	if msg := a.programOrNot(at); msg != "" {
		return msg
	}
	body, err := os.ReadFile(filepath.Join(a.installed, binaryName()))
	if err != nil {
		return fmt.Sprintf("%s/%s cannot be read: %v", at, binaryName(), err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(body)); got != want {
		return fmt.Sprintf("%s/%s is sha256 %s, and %s/%s records %s: run hatch hook arm", at, binaryName(), got, at, pinName, want)
	}
	return ""
}

// programOrNot is why the install's hatch is not a program, or "".
func (a *arming) programOrNot(at string) string {
	fi, err := os.Lstat(filepath.Join(a.installed, binaryName()))
	if err != nil || !fi.Mode().IsRegular() || runsByMode() && fi.Mode().Perm()&0o100 == 0 {
		return fmt.Sprintf("%s/%s is not a program: run hatch hook arm", at, binaryName())
	}
	return ""
}

// named says which hatch the install holds, for armed to print.
func (a *arming) named() string {
	switch a.src {
	case fromPin:
		return fmt.Sprintf("its hatch is %s %s, built from %s (sha256 %x) and its sum file (sha256 %x)", hatchModule, a.pin.version, a.pin.modPath, sha256.Sum256(a.pin.mod), sha256.Sum256(a.pin.sum))
	case fromPath:
		recorded, _ := os.ReadFile(filepath.Join(a.installed, pinName))
		return "its hatch is the one found on PATH when it was armed, " + strings.TrimSpace(string(recorded)) + ", which no ref pins"
	}
	return "its hatch is cmd/hatch built from " + a.commit
}
