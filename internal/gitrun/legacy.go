package gitrun

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/birdtable/go-gitrun/gitenv"
	"github.com/birdtable/go-proc/proc"
)

// This file is the only code of hatch that starts git itself. It runs the calls
// that go-gitrun v0.3.3 has no verb for, and they move to go-gitrun's verbs
// when it has them, and this file goes:
//
//   - a log of a scope of commits (a range, or every ref) that lists each
//     commit's paths or raw changes, or its patch with no context, as text, under
//     --attr-source, which hatch secrets reads to see what gitleaks will scan;
//   - symbolic-ref, which hatch tag reads for the branch and for a remote's
//     default branch;
//   - diff-index --cached with -M, which hatch oscode reads to pair a moved file
//     with the path it had at the merge base;
//   - worktree prune, which hatch hook runs after a throwaway tree's removal by
//     git failed and its folder is gone. It checks nothing out.

// HoldEnv is the variables every git of a scan runs with: no replace refs, no lazy fetch (read by git 2.45 and later),
// and a list of allowed protocols that names none, which every git reads before any setting of the repository, so no
// transport is reached and no program a repository names for one is run on any version.
func HoldEnv() []string {
	return []string{"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=-", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ATTR_NOSYSTEM=1"}
}

// noFetch is args behind a setting that lets git reach no remote, and no program or address a repository names for
// one: an object a repository lacks is an error of the run, never a fetch. The runs below also set HoldEnv.
func noFetch(args []string) []string {
	return append([]string{"-c", "protocol.allow=never"}, args...)
}

// Run runs git in dir with args and returns its result, whatever its exit
// code. The environment is gitenv.Env over proc.Bare, so no variable of the
// caller's and no configuration of the host's moves it, with replace refs
// off; the arguments are gitenv.ReadArgs, so no hook and no file system
// monitor of the folder's runs. An error is a git that did not start, or a
// run that was ended at its bounds.
func (g Git) Run(ctx context.Context, dir string, args ...string) (proc.Result, error) {
	return g.RunInput(ctx, dir, nil, args...)
}

// RunInput is Run with stdin as what git reads, for what must not be an argument.
func (g Git) RunInput(ctx context.Context, dir string, stdin io.Reader, args ...string) (proc.Result, error) {
	return proc.Run(ctx, proc.Cmd{
		Stdin:     stdin,
		Path:      g.Path,
		Args:      gitenv.ReadArgs(g.at(dir), noFetch(args)...),
		Env:       gitenv.Env(proc.Bare(), g.hold()...),
		Timeout:   g.Timeout,
		MaxOutput: g.MaxOutput,
		// Windows refuses a run of no Drain: it bounds each read of the
		// output after the kill, and git leaves nothing behind it.
		Drain: 2 * time.Second,
	})
}

// Stream is Run with git's stdout given to out as it is written, so no byte of it is held and none is capped: the
// patch of a large history is counted while it is read. Stderr is dropped, so Result holds neither stream. A run past Timeout is ended, and is an error, as in Run.
func (g Git) Stream(ctx context.Context, dir string, out io.Writer, args ...string) (proc.Result, error) {
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      g.Path,
		Args:      gitenv.ReadArgs(g.at(dir), noFetch(args)...),
		Env:       gitenv.Env(proc.Bare(), g.hold()...),
		Timeout:   g.Timeout,
		Stdout:    out,
		Stderr:    io.Discard,
		Stream:    true,
		MaxOutput: math.MaxInt,
		Drain:     2 * time.Second,
	})
	if err != nil {
		return res, fmt.Errorf("git, streamed: %w", err)
	}
	return res, nil
}

// Sizes is the size in bytes of each object of ids in dir, in one git run (cat-file --batch-check): a range that adds
// thousands of files costs one process, not one for each. An id git cannot find is an error.
func (g Git) Sizes(ctx context.Context, dir string, ids []string) (map[string]int64, error) {
	res, err := proc.Run(ctx, proc.Cmd{
		Path:      g.Path,
		Args:      gitenv.ReadArgs(g.at(dir), noFetch([]string{"cat-file", "--batch-check=%(objectname) %(objectsize)"})...),
		Env:       gitenv.Env(proc.Bare(), g.hold()...),
		Stdin:     strings.NewReader(strings.Join(ids, "\n") + "\n"),
		Timeout:   g.Timeout,
		MaxOutput: g.MaxOutput,
		Drain:     2 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("git, sizing objects: %w", err)
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("git cat-file --batch-check exited %d", res.Code)
	}
	sizes := make(map[string]int64, len(ids))
	for line := range strings.SplitSeq(string(res.Stdout), "\n") {
		if line == "" {
			continue
		}
		id, num, ok := strings.Cut(line, " ")
		n, err := strconv.ParseInt(num, 10, 64)
		if !ok || err != nil || n < 0 {
			return nil, fmt.Errorf("git cat-file --batch-check gave no size: %q", line)
		}
		sizes[id] = n
	}
	for _, id := range ids {
		if _, ok := sizes[id]; !ok {
			return nil, fmt.Errorf("git gave no size for %s", id)
		}
	}
	return sizes, nil
}

// at is the folder a run of g reads: Over when g was given one, else dir.
func (g Git) at(dir string) string {
	if g.Over != "" {
		return g.Over
	}
	return dir
}

// hold is HoldEnv, and with Over the same folder named as GIT_DIR, so git never looks for a repository.
func (g Git) hold() []string {
	if g.Over == "" {
		return HoldEnv()
	}
	return append(HoldEnv(), "GIT_DIR="+g.Over)
}

// Hold is the environment of a run of g that reads Over: HoldEnv, with GIT_DIR named.
func (g Git) Hold() []string { return g.hold() }

// AddTracked records the on-disk text of every tracked file of the work tree at top into index, a copy of the
// repository's own that the caller made, and the real index is not touched. Git is told to take no shortcut a
// repository's settings give it: a file is compared by every field of its stat, and a setting that names every file
// unchanged (core.ignoreStat) is off, so a file edited to the same size, its modification time put back, is hashed.
// Conversions of the file's text are off as well: the bytes on disk are the bytes recorded. attrs is the empty
// tree's id, the source of attributes, so none of the tree names a filter or a line ending; the git directory is
// gitDir, one made for the run with no info/attributes file, and core.attributesFile is the null device, so no attribute
// of the repository or the account names one either (ident, a filter, working-tree-encoding): each file is hashed raw.
// objects is the repository's object folder, where the blobs are written, so the tree that follows is the repository's.
//
// index is a file of the caller's that need not exist, and listing is the repository's own index as `git ls-files -s
// -z` prints it: the index is built from it with no stat data, so no field of a file's stat (on Windows, git reads no
// inode and a creation time for ctime, and a file edited to the same size with its time put back differs in none)
// can say a file is unchanged, and every file is hashed.
func (g Git) AddTracked(ctx context.Context, in Tracked) error {
	top, index, attrs, gitDir, objects, listing := in.Top, in.Index, in.Attrs, in.GitDir, in.Objects, in.Listing
	run := func(stdin string, env []string, args ...string) (int, string, error) {
		res, err := proc.Run(ctx, proc.Cmd{
			Path:      g.Path,
			Args:      gitenv.ReadArgs(top, noFetch(args)...),
			Env:       gitenv.Env(proc.Bare(), append(append(HoldEnv(), "GIT_INDEX_FILE="+index), env...)...),
			Stdin:     strings.NewReader(stdin),
			Timeout:   g.Timeout,
			MaxOutput: g.MaxOutput,
			Drain:     2 * time.Second,
		})
		if err != nil {
			return 0, "", fmt.Errorf("git did not run: %w", err)
		}
		return res.Code, strings.TrimSpace(string(res.Stderr)), nil
	}
	// Two settings are forced for both calls: the names are the index's own, compared as they are written (no
	// core.ignoreCase, which the run's directory takes from a probe of the temp folder, not from the repository), and
	// the copy of the index is one file (no core.splitIndex, whose shared index the add could not find beside it).
	forced := []string{"-c", "core.ignoreCase=false", "-c", "core.splitIndex=false"}
	code, _, err := run(listing, nil, append(forced, "update-index", "-z", "--index-info")...)
	if err != nil {
		return fmt.Errorf("git, forgetting the stat of the index: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("git update-index --index-info exited %d", code)
	}
	// git add --update says of a file it cannot read ("Permission denied", a path too long) on stderr and exits 0,
	// keeping the index's blob for it: any word on stderr is a file the record does not hold, and fails by what git said.
	// core.longpaths is on whatever the repository says, so a path past MAX_PATH is read on Windows too.
	args := append(forced,
		"-c", "core.longpaths=true", "-c", "core.ignoreStat=false", "-c", "core.checkStat=default", "-c", "core.trustctime=true",
		"-c", "core.autocrlf=false", "-c", "core.safecrlf=false", "-c", "core.fileMode=true",
		"-c", "core.sparseCheckout=false", "-c", "core.sparseCheckoutCone=false",
		"-c", "core.attributesFile="+os.DevNull)
	// The run's directory has none of the repository's settings, and one of them is about what the add writes: who
	// may write the folders of the objects it makes.
	if in.Shared != "" {
		args = append(args, "-c", "core.sharedRepository="+in.Shared)
	}
	code, said, err := run("", []string{"GIT_DIR=" + gitDir, "GIT_WORK_TREE=" + top, "GIT_OBJECT_DIRECTORY=" + objects},
		append(args, "--attr-source="+attrs, "add", "--update", "--sparse")...)
	if err != nil {
		return fmt.Errorf("git, recording the work tree: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("git add --update exited %d: %s", code, said)
	}
	if said != "" {
		return fmt.Errorf("git could not read a tracked file: %s", said)
	}
	return nil
}

// Tracked is what AddTracked is given: the work tree (Top), the copy of the index to fill (Index), the empty tree's id
// (Attrs), the git directory made for the run (GitDir), the repository's object folder (Objects), and the repository's
// index as `git ls-files --stage -z` printed it (Listing). Shared is the repository's own core.sharedRepository, as written
// there, or empty where it sets none.
type Tracked struct {
	Top, Index, Attrs, GitDir, Objects, Listing, Shared string
}
