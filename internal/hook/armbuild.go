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
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// shaName is the file of the install that records the commit its hatch was built from.
const shaName = "hatch.sha"

// buildTimeout bounds the go build of the armed hatch, which may fetch modules.
const buildTimeout = 15 * time.Minute

// binaryName is the file of the install that holds the hatch built from the ref: what the hooks run, so a
// branch's own code is never the check on the branch.
func binaryName() string { return proc.LocalFileName("hatch") }

// reserved is whether name is a file the install keeps for the build, which a hooks folder may not hold.
func reserved(name string) bool {
	return name == binaryName() || name == shaName || name == pinName || name == "hatch"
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
	g := a.git
	g.Timeout = buildTimeout
	g.MaxOutput = 1 << 30
	res, err := g.Run(ctx, a.top, "archive", "--format=tar", a.commit)
	if err != nil {
		return nil, fmt.Errorf("git archive of %s: %w", a.commit, err)
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("git archive of %s exited %d: %s", a.commit, res.Code, strings.TrimSpace(string(res.Stderr)))
	}
	src, err := os.MkdirTemp("", "hatch-armed-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(src) }()
	if err := untar(res.Stdout, src); err != nil {
		return nil, fmt.Errorf("%s cannot be unpacked: %w", a.commit, err)
	}
	env, err := allowed(ctx, a.environ, nil)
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

// goBuild builds the package into out with the go the env's PATH finds, in dir, and returns the program's bytes.
func (a *arming) goBuild(ctx context.Context, dir string, env []string, out, pkg string) ([]byte, error) {
	goPath, err := lookGo(env)
	if err != nil {
		return nil, err
	}
	b, err := proc.Run(ctx, proc.Cmd{
		Path:      goPath,
		Args:      []string{"build", "-mod=readonly", "-o", out, pkg},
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
