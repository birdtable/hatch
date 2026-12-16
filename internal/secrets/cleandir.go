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
// attributes, and a replace ref only as one more tip), whose objects are the repository's, named as its alternates. Every git of the scan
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
		trees, err := g.Run(ctx, top, "worktree", "list", "--porcelain")
		if err != nil || trees.Code != 0 {
			return g, remove, "git could not list the repository's work trees"
		}
		listed += workTreeHeads(string(trees.Stdout))
		main, reason := commonHead(ctx, g, top)
		if reason != "" {
			return g, remove, reason
		}
		listed += main
	}
	folder, rm, err := freshFolder("hatch-secrets-gitdir-")
	if err != nil {
		return g, remove, "a folder for the scan's git directory cannot be made: " + gitrun.Bare(err).Error()
	}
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
		if err := writeRefs(ctx, g, top, folder, listed); err != nil {
			return fail("%v", err)
		}
	}
	g.Over = folder
	return g, rm, ""
}

// workTreeHeads is the HEAD of each work tree that git's worktree list printed (--porcelain), as a ref a line under
// a name of hatch's own, the form for-each-ref prints: the log of --all reads the HEAD of every work tree, and only
// this one's is the dir's own HEAD.
func workTreeHeads(porcelain string) string {
	var b strings.Builder
	n := 0
	for line := range strings.SplitSeq(porcelain, "\n") {
		id, ok := strings.CutPrefix(strings.TrimSpace(line), "HEAD ")
		if !ok || strings.Trim(id, "0") == "" {
			continue
		}
		n++
		fmt.Fprintf(&b, "%s refs/hatch/worktree-%d\n", id, n)
	}
	return b.String()
}

// commonHead is the HEAD of the repository's common directory, the main work tree's, as a ref line of hatch's own, read
// from the directory itself: the work tree list prints no HEAD for a main work tree that git calls bare, and the log
// of --all reads it all the same. A HEAD on no commit gives no line.
func commonHead(ctx context.Context, g gitrun.Git, top string) (line, reason string) {
	common, err := g.Read(ctx, top, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, gitrun.Expr)
	if err != nil {
		return "", "git could not say where the repository's common directory is: " + gitrun.Bare(err).Error()
	}
	g.Over = strings.TrimSpace(common) // named as GIT_DIR, as the clean dir is: no search, so safe.bareRepository holds nothing back
	id, err := g.Commit(ctx, top, "HEAD")
	if errors.Is(err, gitrun.ErrNoCommit) {
		if unbornBranch(ctx, g, top) {
			return "", ""
		}
		return "", "the HEAD of the repository's common directory names no commit, and is no branch not yet born"
	}
	if err != nil {
		return "", "git could not read the HEAD of the repository's common directory: " + gitrun.Bare(err).Error()
	}
	return id + " refs/hatch/worktree-main\n", ""
}

// unbornBranch is whether the HEAD g reads is a branch (or other ref) that does not exist yet: the only HEAD that
// names no commit and leaves nothing unscanned.
func unbornBranch(ctx context.Context, g gitrun.Git, top string) bool {
	sym, err := g.Run(ctx, top, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || sym.Code != 0 {
		return false
	}
	name := strings.TrimSpace(string(sym.Stdout))
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	res, err := g.Run(ctx, top, "rev-parse", "--verify", "--quiet", "--end-of-options", name)
	return err == nil && res.Code == 1
}

// writeRefs fills folder with the refs listed (a ref a line, as for-each-ref printed them) in one packed-refs file, as
// the repository has them, a replace ref as one more tip, and with HEAD where it names a commit, as the log of --all
// reads it, even when it is detached.
func writeRefs(ctx context.Context, g gitrun.Git, top, folder, listed string) error {
	var b strings.Builder
	for line := range strings.SplitSeq(listed, "\n") {
		if _, _, ok := strings.Cut(line, " "); ok {
			b.WriteString(line + "\n")
		}
	}
	if err := os.WriteFile(filepath.Join(folder, "packed-refs"), []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("the scan's git directory cannot be filled: %w", gitrun.Bare(err))
	}
	head, err := g.Commit(ctx, top, "HEAD")
	if errors.Is(err, gitrun.ErrNoCommit) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("git could not read HEAD: %w", gitrun.Bare(err))
	}
	if err := os.WriteFile(filepath.Join(folder, "HEAD"), []byte(head+"\n"), 0o600); err != nil {
		return fmt.Errorf("the scan's git directory cannot be filled: %w", gitrun.Bare(err))
	}
	return nil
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
	listing, err := g.Run(ctx, top, "ls-files", "--stage", "-z")
	if err != nil || listing.Code != 0 {
		return "", "git could not list the index"
	}
	objects, err := g.Read(ctx, top, []string{"rev-parse", "--path-format=absolute", "--git-path", "objects"}, gitrun.Expr)
	if err != nil {
		return "", "git could not say where the repository's objects are: " + gitrun.Bare(err).Error()
	}
	// The one setting of the repository that the run's directory cannot give the add: the modes of what it writes.
	shared := ""
	if res, err := g.Run(ctx, top, "config", "--includes", "--null", "--get-regexp", `^core\.sharedrepository$`); err != nil || res.Code > 1 {
		return "", "git could not read core.sharedRepository"
	} else if res.Code == 0 {
		shared = lastShared(string(res.Stdout))
	}
	// A git directory of the run's own: no info/attributes file of the repository's is read by the record.
	clean, removeClean, reason := cleanDir(ctx, g, top, objectFormat(attrs), false)
	if reason != "" {
		return "", errors.Join(errors.New(reason), removeClean()).Error()
	}
	folder, remove, err := freshFolder("hatch-secrets-index-")
	if err != nil {
		return "", errors.Join(fmt.Errorf("a folder for a copy of the index cannot be made: %w", gitrun.Bare(err)), removeClean()).Error()
	}
	tree, reason := func() (string, string) {
		copyOf := filepath.Join(folder, "index")
		in := gitrun.Tracked{Top: top, Index: copyOf, Attrs: attrs, GitDir: clean.Over, Objects: strings.TrimSpace(objects), Listing: string(listing.Stdout), Shared: shared}
		if err := g.AddTracked(ctx, in); err != nil {
			return "", "git could not record the work tree: " + gitrun.Bare(err).Error()
		}
		t, err := g.R.WriteTree(ctx, top, copyOf)
		if err != nil {
			return "", "git could not write the tree of the work tree: " + gitrun.Bare(err).Error()
		}
		return strings.TrimSpace(t), ""
	}()
	if err := errors.Join(remove(), removeClean()); err != nil && reason == "" {
		return "", "the copy of the index could not be removed: " + gitrun.Bare(err).Error()
	}
	return tree, reason
}

// lastShared is the value of core.sharedRepository that git acts on, from the records `git config --null
// --get-regexp` printed: the last one alone, as git reads it. A record is `key\nvalue` and ends in a NUL; a key set
// with no value is the key alone, which git reads as true, and a value of nothing is false.
func lastShared(out string) string {
	records := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	last := records[len(records)-1]
	_, value, hasValue := strings.Cut(last, "\n")
	switch {
	case !hasValue:
		return "true"
	case value == "":
		return "false"
	}
	return value
}
