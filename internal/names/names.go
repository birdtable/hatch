// Package names checks a hashed list of forbidden names against what a
// project publishes: its tracked files and their paths, its branch name, each
// commit past a base the caller names (message, added lines, added paths),
// the authors' addresses, and text on stdin.
//
// Built on: the standard library, internal/gitrun (every git call, through
// go-gitrun's typed verbs), and go-files'
// trust.ReadOwned (the list and the exceptions file, 1 MiB at most).
// Adds: the list line (a SHA-256, then an optional letter count and what), the
// matcher (runs of 1 to 4 words, joined by a space and run together; with a
// count, a word glued inside a longer one and hyphen-joined words), the
// exceptions file, and plants built at run time before every scan.
// Configured by: the caller, in every flag of hatch names, and the trusted
// mounts in HATCH_MOUNTS, which the hatch command reads. The list, by an
// absolute, clean path outside the work tree, its exceptions and the address
// pattern are the caller's; the package holds none. A name is never printed:
// a finding is <name>, a file and a line.
package names

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/birdtable/go-files/confine"
	"github.com/birdtable/go-files/trust"
	"github.com/birdtable/hatch/internal/gitrun"
)

const (
	exitClean   = 0
	exitFound   = 1
	exitUsage   = 2
	exitNoGit   = 3
	maxStdin    = 4 << 20
	gitTimeout  = 2 * time.Minute
	gitMaxBytes = 256 << 20
)

const usage = `usage: hatch names --list <file> [--outside-tree] [--exceptions <file>] [--dir <folder>] [--tree] [--branch] [--base <rev>] [--addresses <regexp>] [--stdin]
       hatch names hash [--letters]   (reads the name from stdin, never from an argument)

--list          the list of hashed names (required), an absolute, clean path: a line is a SHA-256 in
                hex, then an optional letter count and a what; blank lines and lines that start with
                # are passed over. A list inside the work tree scanned is refused, by file identity,
                so a spelling in another case on a case-insensitive disk is refused too
--outside-tree  accepted for callers of v0.9.0, where it was opt-in; a list outside the tree is always required
--exceptions    the exceptions file: one exception a block, keys file, pattern, what and why
--dir           a folder of the repository to scan (default .)
--tree          scan every tracked file and its path
--branch        scan the branch name
--base          scan each commit past this revision: its message, every header past its tree and
                parents (the author's and committer's too), the lines and paths it adds
--addresses     a regular expression each commit's author and committer address must match whole
--stdin         scan the text on stdin, as for a pull request's title and body

HATCH_MOUNTS, read by the hatch command, names the folders root mounted a disk on, in the system's
list form (: on Unix, ; on Windows), each absolute and clean; a disk mounted nosuid there is judged by
its owners in place of refused, on Linux. An entry that is empty, not absolute and clean, or no mount's
root refuses a scan with exit 2; hatch names hash reads no mount.

The list and the exceptions file are each read as a regular file, through no link, that the running
account (or the system) owns and no other account can write, 1 MiB at most; a refusal names the flag
and a reason, never the path.

At least one of --tree, --branch, --base and --stdin is required. A finding prints as <name>, the
file and the line; the name, the text around it and the list never print. A clean run prints one
line: hatch names: <n> files, <m> commits read: no name found. A tracked file gone from disk is left
out of the files read, its path still judged, and a HEAD on no branch gives --branch no name to read.

exit codes of hatch names:
  0  clean
  1  a finding
  2  a usage or run error, a list or surface that cannot be read, or a plant the scan missed
  3  git not found on PATH
`

// Run runs hatch names and returns its exit code. It fails closed: anything
// it cannot read or prove is exit 2, never a pass. The list and the exceptions
// file are read as trust.ReadOwned reads them; mounts are the caller's, passed
// to it.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, mounts ...trust.Who) int {
	if len(args) > 0 && args[0] == "hash" {
		return runHash(ctx, args[1:], stdin, stdout, stderr)
	}
	fl := flag.NewFlagSet("names", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	var (
		listPath, exPath, dir, base, addr string
		outside, tree, branch, readStdin  bool
	)
	fl.StringVar(&listPath, "list", "", "")
	fl.StringVar(&exPath, "exceptions", "", "")
	fl.StringVar(&dir, "dir", ".", "")
	fl.StringVar(&base, "base", "", "")
	fl.StringVar(&addr, "addresses", "", "")
	fl.BoolVar(&outside, "outside-tree", false, "")
	fl.BoolVar(&tree, "tree", false, "")
	fl.BoolVar(&branch, "branch", false, "")
	fl.BoolVar(&readStdin, "stdin", false, "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if listPath == "" || !(tree || branch || base != "" || readStdin) {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	// outside was opt-in at v0.9.0; the list is now held outside the tree on
	// every run, and the flag is accepted so a caller's line still parses.
	_ = outside
	if !filepath.IsAbs(listPath) || filepath.Clean(listPath) != listPath {
		fmt.Fprintln(stderr, "hatch names: --list must be an absolute, clean path")
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "hatch names: %v\n", gitrun.Bare(err))
		if errors.Is(err, gitrun.ErrNoGit) {
			return exitNoGit
		}
		return exitUsage
	}
	if addr != "" && base == "" {
		return fail(errors.New("--addresses reads the author and committer of each commit past a base, so it needs --base"))
	}
	addresses, err := compileAddresses(addr)
	if err != nil {
		return fail(err)
	}
	if err := prove(); err != nil {
		return fail(err)
	}
	listData, err := readOwned("--list", listPath, mounts...)
	if err != nil {
		return fail(err)
	}
	l, err := ReadList(listData)
	if err != nil {
		return fail(err)
	}
	var ex *Exceptions
	if exPath != "" {
		data, err := readOwned("--exceptions", exPath, mounts...)
		if err != nil {
			return fail(err)
		}
		if ex, err = ReadExceptions(data); err != nil {
			return fail(err)
		}
	}
	g, err := gitrun.Open(gitTimeout, gitMaxBytes)
	if err != nil {
		return fail(err)
	}
	s := scanner{git: g}
	if tree || branch || base != "" {
		if err := s.refuseInside(ctx, dir, listPath); err != nil {
			return fail(err)
		}
	}
	t, err := s.read(ctx, dir, want{tree: tree, branch: branch, base: base})
	if err != nil {
		return fail(err)
	}
	if readStdin {
		data, err := readAll(ctx, io.LimitReader(stdin, maxStdin+1))
		switch {
		case err != nil:
			return fail(fmt.Errorf("stdin cannot be read: %w", err))
		case len(data) > maxStdin:
			return fail(errors.New("stdin is longer than 4 MiB"))
		case len(bytes.TrimSpace(data)) == 0:
			return fail(fmt.Errorf("%w: stdin is empty", ErrEmpty))
		}
		t.stdin = string(data)
	}
	fs := judge(l, ex, t, addresses)
	for _, f := range fs {
		fmt.Fprintln(stdout, f.text)
	}
	if len(fs) > 0 {
		fmt.Fprintf(stderr, "hatch names: %d finding(s)\n", len(fs))
		return exitFound
	}
	fmt.Fprintf(stdout, "hatch names: %d files, %d commits read: no name found\n", len(t.files), len(t.commits))
	return exitClean
}

// refuseInside is an error when the list lies inside the work tree dir is
// in. Each folder above the list is held to the tree's top by file identity,
// os.SameFile, not by its spelling, so on a case-insensitive disk a path that
// spells the tree in another case is the same folder and is refused. The
// folders are walked as the path spells them, and as go-files'
// confine.ResolveVia walks the path, with every link on it followed one hop at
// a time, on Windows a junction too, which filepath.EvalSymlinks has not
// followed since Go 1.23: each folder the walk looks in, each link's own
// folder and each folder a link leads through among them, and then the folder
// the answer is in, is held to the tree's top. So a link or a junction outside
// the tree to a folder inside it is refused, and so is a link in the tree to a
// list outside it, however the path reaches the link, since a commit can
// change that link. TestALinkInTheTreeReachedFromOutsideIsRefused holds the
// path through two links. A path the walk refuses, or a folder above the
// list that cannot be read, refuses the run, as every guard here fails
// closed; a folder that is not there is stepped over, and the read of --list
// refuses a list in none. A list git does not track is refused all the same,
// since a commit, or a checkout of one, can still write it.
func (s scanner) refuseInside(ctx context.Context, dir, list string) error {
	top, err := s.git.Top(ctx, dir)
	if err != nil {
		return err
	}
	topInfo, err := os.Stat(top)
	if err != nil {
		return fmt.Errorf("the work tree cannot be read: %w", gitrun.Bare(err))
	}
	errInside := errors.New("the list lies inside the work tree: keep it outside every tree a scan reads")
	errRead := errors.New("a folder above the list cannot be read, so whether it lies inside the work tree is unknown")
	// held is whether the folder at start, or one above it, is the tree's top.
	held := func(start string) error {
		for p := start; ; p = filepath.Dir(p) {
			info, err := os.Stat(p)
			switch {
			case errors.Is(err, os.ErrNotExist):
			case err != nil:
				return errRead
			case os.SameFile(info, topInfo):
				return errInside
			}
			if filepath.Dir(p) == p {
				return nil
			}
		}
	}
	// Each folder the walk of the path looks in, each link's own folder and each
	// folder a link leads through among them, is held to the tree's top.
	resolved, err := confine.ResolveVia(list, func(name string, info fs.FileInfo) error {
		if os.SameFile(info, topInfo) {
			return errInside
		}
		return held(name)
	})
	switch {
	case errors.Is(err, errInside), errors.Is(err, errRead):
		return err
	case err != nil:
		return errors.New("the path of the list cannot be resolved, so whether it lies inside the work tree is unknown")
	}
	for _, start := range []string{filepath.Dir(list), filepath.Dir(resolved)} {
		if err := held(start); err != nil {
			return err
		}
	}
	return nil
}

// compileAddresses is the pattern --addresses names, made to match whole,
// nil when none is given.
func compileAddresses(p string) (*regexp.Regexp, error) {
	if p == "" {
		return nil, nil
	}
	re, err := whole(p)
	if err != nil {
		return nil, errors.New("--addresses is not a regular expression")
	}
	return re, nil
}

// runHash prints the list lines of the name on stdin. The name never comes
// from an argument, which a shell history and a process list would keep.
func runHash(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("names hash", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	letters := fl.Bool("letters", false, "")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	data, err := readAll(ctx, io.LimitReader(stdin, 4096))
	if err != nil {
		fmt.Fprintln(stderr, "hatch names: stdin cannot be read")
		return exitUsage
	}
	out, err := HashLines(strings.TrimRight(string(data), "\r\n"), *letters)
	if err != nil {
		fmt.Fprintf(stderr, "hatch names: %v\n", err)
		return exitUsage
	}
	for _, line := range out {
		fmt.Fprintln(stdout, line)
	}
	return exitClean
}

// readAll is io.ReadAll of r, given up when ctx ends: a stdin left open, as a pipe nobody writes or
// closes, does not keep hatch from ending on a TERM or an interrupt.
func readAll(ctx context.Context, r io.Reader) ([]byte, error) {
	type read struct {
		data []byte
		err  error
	}
	done := make(chan read, 1)
	go func() {
		data, err := io.ReadAll(r)
		done <- read{data, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
