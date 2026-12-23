// Package gitrun is hatch's adapter over go-gitrun: the helpers that put each
// of hatch's git calls on go-gitrun's verbs.
//
// Built on: the standard library and github.com/birdtable/go-gitrun (its
// gitrun package).
// Adds: Open, which makes the Git every command reads a repository with, whose
// R is go-gitrun's, and Do, Read, Top, Cut, Paths and Expr, which run hatch's
// reads through R, so each git process these start is a go-gitrun verb, and
// AddWorktree, which adds a work tree through R. The one exception is
// legacy.go, the minimal runner for the calls go-gitrun has no verb for.
// Configured by: the command, which gives the deadline and the output cap.
package gitrun

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	gg "github.com/birdtable/go-gitrun/gitrun"
)

// ErrNoGit is a PATH that holds no git.
var ErrNoGit = errors.New("git not found on PATH")

// Git is the git on PATH and the bounds of each run of it.
type Git struct {
	// Path is git's absolute path, as Find gives it.
	Path string
	// Timeout is how long one run may take, and MaxOutput how many bytes of
	// each stream it may write. A run past either is ended, and is an error.
	Timeout   time.Duration
	MaxOutput int
	// R is go-gitrun's Git at Path, which Open makes. Do, Top, Cut and Paths
	// run through it, so a Git made as a struct literal has none and they
	// refuse. Run (legacy.go) does not use it.
	R *gg.Git
	// Over, when set, is the folder every run of this Git reads in place of the one a call names: a bare git
	// directory hatch made, which holds no configuration of the repository it reads through its alternates.
	Over string
}

// maxDeadline is the longest a go-gitrun run may take, which its New holds.
const maxDeadline = 10 * time.Second

// Open is the Git of the git on PATH, held to timeout and maxOutput. A
// timeout past go-gitrun's 10 seconds is 10 seconds for the runs through R,
// and the whole timeout for the runs Run makes.
func Open(timeout time.Duration, maxOutput int) (Git, error) {
	return open(timeout, maxOutput)
}

// OpenLogin is Open for a command that asks a remote: the Git it makes is given
// the account's home, so git reads the account's configuration and sign-in
// there, which go-gitrun's RemoteRefs needs. A home that cannot be found is an
// error, as a remote could not be asked without it.
func OpenLogin(timeout time.Duration, maxOutput int) (Git, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Git{}, fmt.Errorf("the account's home cannot be found: %w", Bare(err))
	}
	return open(timeout, maxOutput, gg.WithHome(home))
}

func open(timeout time.Duration, maxOutput int, opts ...gg.Option) (Git, error) {
	p, err := Find()
	if err != nil {
		return Git{}, err
	}
	r, err := gg.New(p, append([]gg.Option{gg.WithDeadline(min(max(timeout, time.Second), maxDeadline))}, opts...)...)
	if err != nil {
		return Git{}, fmt.Errorf("git at %s cannot be run: %w", p, Bare(err))
	}
	return Git{Path: p, Timeout: timeout, MaxOutput: maxOutput, R: r}, nil
}

// EmptyOrigin says whether base names no commit in the clone at top and
// origin, asked now, holds no ref at all: the state before a first push. g is
// OpenLogin's, as origin is asked. An origin that cannot be asked is an error,
// since what it holds is then unknown.
func EmptyOrigin(ctx context.Context, g Git, top, base string) (bool, error) {
	if _, err := g.Commit(ctx, top, base); err == nil {
		return false, nil
	}
	refs, err := g.R.RemoteRefs(ctx, top, "origin", gg.AllRefs())
	if err != nil {
		return false, &Told{Words: base + " is no commit, and origin could not be asked whether it is empty", Cause: Bare(err)}
	}
	return len(refs) == 0, nil
}

// Find is the absolute path of the git on PATH, or ErrNoGit.
func Find() (string, error) {
	p, err := exec.LookPath("git")
	if errors.Is(err, exec.ErrNotFound) {
		return "", ErrNoGit
	}
	if err != nil {
		return "", err
	}
	return filepath.Abs(p)
}

// ReadTracked reads the tracked file rel under root as it is on disk. A link
// is read as its target, which is what git stores. ok is false for a file
// deleted from disk and for a name that is neither a file nor a link (a
// submodule's folder). An error holds no path: a path may hold what the
// caller guards.
func ReadTracked(root, rel string) (data []byte, ok bool, err error) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, Bare(err)
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return nil, false, Bare(err)
		}
		return []byte(target), true, nil
	case !info.Mode().IsRegular():
		return nil, false, nil
	}
	data, err = os.ReadFile(full) //nolint:gosec // a tracked file of the repository the caller named
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, Bare(err)
	}
	return data, true, nil
}

// Bare is err without the path a file error carries, for a caller whose
// path may hold what it guards.
func Bare(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: %w", pe.Op, pe.Err)
	}
	return err
}
