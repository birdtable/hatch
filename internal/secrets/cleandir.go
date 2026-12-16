package secrets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// cleanDir is a git directory hatch makes for one scan, and answers g reading it in place of the repository: a bare
// directory with git's own config and nothing else (no hook, no info file, no shallow file, no remote, no
// attributes, no replace ref), whose objects are the repository's, named as its alternates. Every git of the scan
// and gitleaks's own run in it, so no setting of the repository is read, and git reads none of its files that is
// not an object: nothing is copied of its config, graft, shallow, promisor, commit-graph or index.
//
// format is the repository's object format. refs are the refs the scan reads and the commits they name; a scan of
// one commit or one range names its commits by id, and needs none. remove is the call that deletes the directory.
func cleanDir(ctx context.Context, g gitrun.Git, top, format string, refs bool) (clean gitrun.Git, remove func() error, reason string) {
	remove = func() error { return nil }
	g.MaxOutput = maxOutput
	objects, err := g.Read(ctx, top, []string{"rev-parse", "--path-format=absolute", "--git-path", "objects"}, gitrun.Expr)
	if err != nil {
		return g, remove, "git could not say where the repository's objects are: " + gitrun.Bare(err).Error()
	}
	objects = strings.TrimSpace(objects)
	if strings.ContainsAny(objects, "\n\r") {
		return g, remove, "the repository's object folder has a line break in its name, which git's alternates file cannot hold"
	}
	var listed string
	if refs {
		out, err := g.Run(ctx, top, "for-each-ref", "--format=%(objectname) %(refname)")
		if err != nil || out.Code != 0 {
			return g, remove, "git could not list the repository's refs"
		}
		listed = string(out.Stdout)
	}
	folder, rm, err := freshFolder("hatch-secrets-gitdir-")
	if err != nil {
		return g, remove, "a folder for the scan's git directory cannot be made: " + gitrun.Bare(err).Error()
	}
	remove = rm
	fail := func(format string, a ...any) (gitrun.Git, func() error, string) {
		return g, rm, fmt.Sprintf(format, a...)
	}
	args := []string{"init", "--quiet", "--bare", "--template="}
	if format != "sha1" {
		args = append(args, "--object-format="+format)
	}
	if res, err := g.Run(ctx, folder, append(args, ".")...); err != nil {
		return fail("git could not make the scan's git directory: %v", gitrun.Bare(err))
	} else if res.Code != 0 {
		return fail("git could not make the scan's git directory: exit %d", res.Code)
	}
	if err := os.MkdirAll(filepath.Join(folder, "objects", "info"), 0o700); err != nil {
		return fail("the scan's git directory cannot be filled: %v", gitrun.Bare(err))
	}
	if err := os.WriteFile(filepath.Join(folder, "objects", "info", "alternates"), []byte(filepath.ToSlash(objects)+"\n"), 0o600); err != nil {
		return fail("the scan's git directory cannot be filled: %v", gitrun.Bare(err))
	}
	if refs {
		// One packed-refs file: a ref a line, as the repository has them, but for refs/replace, which is no history.
		var b strings.Builder
		for line := range strings.SplitSeq(listed, "\n") {
			if line == "" {
				continue
			}
			if _, name, ok := strings.Cut(line, " "); !ok || strings.HasPrefix(name, "refs/replace/") {
				continue
			}
			b.WriteString(line + "\n")
		}
		if err := os.WriteFile(filepath.Join(folder, "packed-refs"), []byte(b.String()), 0o600); err != nil {
			return fail("the scan's git directory cannot be filled: %v", gitrun.Bare(err))
		}
		// HEAD, where it names a commit, as the log of --all reads it, even when it is detached.
		if head, err := g.Commit(ctx, top, "HEAD"); err == nil {
			if err := os.WriteFile(filepath.Join(folder, "HEAD"), []byte(head+"\n"), 0o600); err != nil {
				return fail("the scan's git directory cannot be filled: %v", gitrun.Bare(err))
			}
		} else if !errors.Is(err, gitrun.ErrNoCommit) {
			return fail("git could not read HEAD: %v", gitrun.Bare(err))
		}
	}
	g.Over = folder
	return g, rm, ""
}

// objectFormat is the object format attrs, the empty tree's id, belongs to.
func objectFormat(attrs string) string {
	if attrs == emptyTreeSHA256 {
		return "sha256"
	}
	return "sha1"
}

// rangeIDs is rng, a <base>..<head> the caller named, as the ids of the two commits: the same range, readable
// where no ref is.
func rangeIDs(ctx context.Context, g gitrun.Git, top, rng string) (string, string) {
	base, head, _ := strings.Cut(rng, "..")
	var ids [2]string
	for i, name := range []string{base, head} {
		id, err := g.Commit(ctx, top, name)
		if err != nil {
			return "", fmt.Sprintf("git could not read the range %s: %q names no commit: %v", rng, name, gitrun.Bare(err))
		}
		ids[i] = id
	}
	return ids[0] + ".." + ids[1], ""
}

// trackedTree is the id of a tree of every tracked file's text on disk: a copy of the repository's index with
// each file recorded again, whatever git's stat cache says of it. The repository's own index is not written.
func trackedTree(ctx context.Context, g gitrun.Git, top, attrs string) (string, string) {
	g.MaxOutput = maxOutput
	idx, err := g.Read(ctx, top, []string{"rev-parse", "--path-format=absolute", "--git-path", "index"}, gitrun.Expr)
	if err != nil {
		return "", "git could not say where the index is: " + gitrun.Bare(err).Error()
	}
	data, err := os.ReadFile(strings.TrimSpace(idx)) //nolint:gosec // G304: the index git named, copied and never written
	if err != nil {
		return "", "the index could not be copied: " + gitrun.Bare(err).Error()
	}
	folder, remove, err := freshFolder("hatch-secrets-index-")
	if err != nil {
		return "", "a folder for a copy of the index cannot be made: " + gitrun.Bare(err).Error()
	}
	tree, reason := func() (string, string) {
		copyOf := filepath.Join(folder, "index")
		if err := os.WriteFile(copyOf, data, 0o600); err != nil {
			return "", "the copy of the index cannot be written: " + gitrun.Bare(err).Error()
		}
		if err := g.AddTracked(ctx, top, copyOf, attrs); err != nil {
			return "", "git could not record the work tree: " + gitrun.Bare(err).Error()
		}
		t, err := g.R.WriteTree(ctx, top, copyOf)
		if err != nil {
			return "", "git could not write the tree of the work tree: " + gitrun.Bare(err).Error()
		}
		return strings.TrimSpace(t), ""
	}()
	if err := remove(); err != nil && reason == "" {
		return "", "the copy of the index could not be removed: " + gitrun.Bare(err).Error()
	}
	return tree, reason
}
