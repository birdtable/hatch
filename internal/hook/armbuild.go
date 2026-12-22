package hook

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"
	"golang.org/x/mod/semver"
)

// shaName is the file of the install that records the commit its hatch was built from.
const shaName = "hatch.sha"

// buildTimeout bounds the go build of the armed hatch, which may fetch modules.
const buildTimeout = 15 * time.Minute

// binaryName is the file of the install that holds the hatch built from the ref: what the hooks run, so a
// branch's own code is never the check on the branch.
func binaryName() string { return proc.LocalFileName("hatch") }

// versionName is the file of the install that records the version of the hatch that armed it, from hatch v0.19.0 on.
// A hatch that finds a newer version there knows the install may hold files it has no name for, and says so rather
// than read one as a stray hook; an older hatch's arm leaves such an install as it is.
const versionName = "hatch.version"

// selfVersion is the version of this hatch, or "" when it is not a release or a pseudo-version of the module (a
// local build is "(devel)"): such a hatch records none and judges no install newer or older.
var selfVersion = func() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok || !semver.IsValid(bi.Main.Version) {
		return ""
	}
	return bi.Main.Version
}

// newerInstall is the version of the hatch that armed the install when it is newer than this hatch, or "".
func (a *arming) newerInstall() string {
	if a.version == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(a.installed, versionName))
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if semver.IsValid(v) && semver.Compare(v, a.version) > 0 {
		return v
	}
	return ""
}

// reserved is whether name is a file the install keeps for the build, which a hooks folder may not hold.
func reserved(name string) bool {
	return name == binaryName() || name == shaName || name == pinName || name == fromName || name == versionName || name == worktreeName || name == "hatch"
}

// buildFiles returns the two files the install keeps beside the hooks: the hatch the ref's commit gives, by the
// source choose read, and the record of what it was. A build that cannot be made is an error, and nothing is
// installed.
func (a *arming) buildFiles(ctx context.Context) ([]hookFile, error) {
	switch a.src {
	case fromPin:
		return a.buildPinned(ctx)
	case fromPath:
		return a.buildPath(ctx)
	}
	return a.buildRef(ctx)
}

// buildRef builds cmd/hatch as the commit holds it, from git's objects and never the work tree: hatch's own
// clone. It returns the program and the commit it was built from.
func (a *arming) buildRef(ctx context.Context) ([]hookFile, error) {
	var tarball bytes.Buffer
	if err := a.git.R.Archive(ctx, a.top, a.commit, &tarball, 64<<20); err != nil {
		return nil, fmt.Errorf("git archive of %s: %w", a.commit, err)
	}
	src, err := os.MkdirTemp("", "hatch-armed-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(src) }()
	if err := untar(tarball.Bytes(), src); err != nil {
		return nil, fmt.Errorf("%s cannot be unpacked: %w", a.commit, err)
	}
	env, err := allowed(ctx, a.environ, a.keptCache(ctx, a.environ))
	if err != nil {
		return nil, err
	}
	env = append(env, "GOWORK=off")
	env = withGoFlag(env, "-mod=readonly", foldEnvNames)
	out := filepath.Join(src, "armed-out", binaryName())
	body, err := a.goBuild(ctx, src, env, out, "./cmd/hatch")
	if err != nil {
		return nil, fmt.Errorf("go build of cmd/hatch at %s: %w", a.commit, err)
	}
	return []hookFile{{name: binaryName(), exec: true, body: body}, {name: shaName, body: []byte(a.commit + "\n")}}, nil
}

// keptCache is the keep list of arm's builds: GOCACHE when the caller sets it, every spelling of it in environ is an
// absolute path, and it is in no git work tree, so a second arm finds what the first built in go's own build cache.
// go takes a cached output after comparing its size alone and reads no go.sum for a package that hits, so the folder
// is trusted as stored, as the caller's environment is (it names PATH and HOME too): it is kept only where nothing
// less trusted than the caller writes, and a folder in a work tree, which a checkout could write, is left out as
// globalFile refuses a global config there. So is a relative or empty GOCACHE, and go takes its default under the home.
// GOMODCACHE is never kept: go.sum stays the only trust root of a module's content.
func (a *arming) keptCache(ctx context.Context, environ []string) []string {
	found := ""
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(k, "GOCACHE") {
			continue
		}
		if !filepath.IsAbs(v) {
			return nil
		}
		found = v
	}
	if found == "" || a.inWorkTree(ctx, found) {
		return nil
	}
	return []string{"GOCACHE"}
}

// inWorkTree is whether dir, or the first folder above it that exists, is in a git work tree. A look that cannot tell
// is a yes.
func (a *arming) inWorkTree(ctx context.Context, dir string) bool {
	for p := filepath.Clean(dir); ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil {
			top, err := a.workTreeOf(ctx, p)
			return err != nil || top != ""
		}
		if filepath.Dir(p) == p {
			return true
		}
	}
}

// goBuild builds the package into out with the go the env's PATH finds, in dir, and returns the program's bytes.
func (a *arming) goBuild(ctx context.Context, dir string, env []string, out, pkg string) ([]byte, error) {
	goPath, err := lookGo(env)
	if err != nil {
		return nil, err
	}
	b, err := proc.Run(ctx, proc.Cmd{
		Path:      goPath,
		Args:      []string{"build", "-trimpath", "-mod=readonly", "-o", out, pkg},
		Dir:       dir,
		Env:       env,
		Timeout:   buildTimeout,
		MaxOutput: 1 << 20,
		Drain:     proc.DefaultDrain,
	})
	if err != nil {
		return nil, err
	}
	if b.Code != 0 {
		return nil, fmt.Errorf("exited %d: %s", b.Code, strings.TrimSpace(string(b.Stderr)))
	}
	return os.ReadFile(out)
}

// lookGo is go as the build's own PATH finds it.
func lookGo(env []string) (string, error) {
	return find("", "go", env)
}

// untar writes the regular files and folders of a tar into dir, by os.Root, which keeps every name inside it.
// A link and any other entry is left out: the build reads sources.
func untar(data []byte, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	r := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		switch h.Typeflag {
		case tar.TypeDir:
			if name != "." {
				if err := root.MkdirAll(filepath.FromSlash(name), 0o755); err != nil {
					return err
				}
			}
		case tar.TypeReg:
			rel := filepath.FromSlash(name)
			if parent := filepath.Dir(rel); parent != "." {
				if err := root.MkdirAll(parent, 0o755); err != nil {
					return err
				}
			}
			f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(f, r)
			if err := errors.Join(cerr, f.Close()); err != nil {
				return err
			}
		}
	}
}
