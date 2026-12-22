package secrets

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// scanConfigs is the config each gitleaks pass is given, in the order of cfgs
// ("" for gitleaks's own when none is named), the files that a range or a
// staged change may not bring, a cleanup to run when the scan is over, and the
// reason the run is red, or "". own is each --config that is a file of the
// work tree, as a slash path from top.
//
// A range or a staged change never reads its own rules: each --config that is
// a file of the work tree is replaced by a copy of the file as the base of rng
// holds it, and a base with no such file is red. A file of the tree that an
// outside --config extends is held, as it was before.
func scanConfigs(ctx context.Context, g gitrun.Git, top, rng string, cfgs []string, fromBase bool) (passes, own []string, frozen []fs.FileInfo, cleanup func() error, reason string) {
	cleanup = func() error { return nil }
	passes = cfgs
	if len(passes) == 0 {
		passes = []string{""}
	}
	if !fromBase {
		return passes, nil, nil, cleanup, ""
	}
	held, reason := heldConfigs(top, cfgs)
	if reason == "" {
		reason = extendsAPath(top, held[len(cfgs):])
	}
	if reason != "" {
		return nil, nil, nil, cleanup, reason
	}
	// A scope with no .. is one commit with nothing before it (a staged change with no HEAD): it has no base, and
	// its own rules are never taken for one.
	base, _, found := strings.Cut(rng, "..")
	if !found {
		base = ""
	}
	copies, own, cleanup, reason := baseCopies(ctx, g, top, base, cfgs)
	if reason != "" {
		return nil, nil, nil, cleanup, reason
	}
	if len(cfgs) > 0 {
		passes = copies
	}
	return passes, own, configFiles(held[len(cfgs):]), cleanup, ""
}

// baseCopies is each of cfgs, or for one that is a file of the work tree top a
// copy of the file as the commit base holds it, kept in a folder of its own
// that cleanup removes. own is the slash path from top of each file so copied. A reason is why a copy cannot be made: the base holds
// no such file, or one that extends another by path.
func baseCopies(ctx context.Context, g gitrun.Git, top, base string, cfgs []string) (copies, own []string, cleanup func() error, reason string) {
	cleanup = func() error { return nil }
	root, err := os.Stat(top)
	if err != nil {
		return nil, nil, cleanup, fmt.Sprintf("the work tree cannot be read: %v", gitrun.Bare(err))
	}
	var folder string
	for _, c := range cfgs {
		if !inTree(root, c) {
			copies = append(copies, c)
			continue
		}
		rel, body, reason := baseBlob(ctx, g, top, base, c)
		if reason != "" {
			return nil, nil, cleanup, reason
		}
		own = append(own, rel)
		if err := NoExtendPath([]byte(body)); err != nil {
			return nil, nil, cleanup, fmt.Sprintf("--config %s, as the base holds it, extends a path, and a range or a staged change could loosen what it extends: %v", c, err)
		}
		if folder == "" {
			if folder, err = os.MkdirTemp("", "hatch-secrets-"); err != nil {
				return nil, nil, cleanup, "a copy of the base's config cannot be made: " + gitrun.Bare(err).Error()
			}
			cleanup = func() error { return os.RemoveAll(folder) }
		}
		// Each copy has a folder of its own, so two configs of one name do not meet.
		dir, err := os.MkdirTemp(folder, "c")
		if err != nil {
			return nil, nil, cleanup, "a copy of the base's config cannot be made: " + gitrun.Bare(err).Error()
		}
		kept := filepath.Join(dir, filepath.Base(c))
		if err := os.WriteFile(kept, []byte(body), 0o600); err != nil {
			return nil, nil, cleanup, "a copy of the base's config cannot be made: " + gitrun.Bare(err).Error()
		}
		copies = append(copies, kept)
	}
	return copies, own, cleanup, ""
}

// baseBlob is the file config names, a path in the work tree top, as the commit
// base holds it, with its slash path from top, or the reason the base holds none.
func baseBlob(ctx context.Context, g gitrun.Git, top, base, config string) (name, body, reason string) {
	abs, err := filepath.Abs(config)
	if err != nil {
		return "", "", "the config path cannot be resolved: " + gitrun.Bare(err).Error()
	}
	trunk, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", "", fmt.Sprintf("the work tree cannot be read: %v", gitrun.Bare(err))
	}
	// The path is read as named, from the top: the top itself may be reached through a link, and nothing
	// between it and the config may be one, or the base's file at that name is not the file the scan means.
	rel, here := workTreeRel(abs, top, trunk)
	if rel == "" {
		return "", "", fmt.Sprintf("--config %s is in the work tree, but its place there cannot be told, so the base's copy cannot be read", config)
	}
	walk := here
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		walk = filepath.Join(walk, part)
		if info, err := os.Lstat(walk); err != nil {
			return "", "", fmt.Sprintf("--config %s cannot be read: %v", config, gitrun.Bare(err))
		} else if info.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Sprintf("--config %s is, or is under, a link (%s): a range or a staged change reads the base's own copy of the rules, and never follows a link to another file", config, filepath.ToSlash(strings.TrimPrefix(walk, here+string(filepath.Separator))))
		}
	}
	if base == "" {
		return "", "", fmt.Sprintf("--config %q is in the work tree, and what is scanned has no base that holds it: a range or a staged change reads the rules of its base alone. In a repository or on a branch with no commit yet, make the first commit with a --config outside the work tree", filepath.ToSlash(rel))
	}
	listing, err := g.Tree(ctx, top, base, filepath.ToSlash(rel), false)
	if err != nil || (!strings.HasPrefix(listing, "100644 blob ") && !strings.HasPrefix(listing, "100755 blob ")) {
		return "", "", fmt.Sprintf("--config %q is in the work tree, and the base %s holds no regular file there: a range or a staged change reads the rules of its base alone, so a config it adds, or turns into a link, is not read", filepath.ToSlash(rel), base)
	}
	body, err = g.Blob(ctx, top, base+":"+filepath.ToSlash(rel))
	if err != nil {
		return "", "", fmt.Sprintf("--config %q is in the work tree, and the base %s holds no such file: a range or a staged change reads the rules of its base alone, so a config it adds is not read", filepath.ToSlash(rel), base)
	}
	return filepath.ToSlash(rel), body, ""
}

// workTreeRel is abs as a path below the work tree, and the folder it is taken from: the shortest folder above abs
// that is top, trunk (top with its links resolved), or a spelling of it through links above the work tree, as
// /var is for /private/var on a Mac. Nothing below that folder is resolved, so a link in the path is still seen.
func workTreeRel(abs, top, trunk string) (rel, here string) {
	var above []string
	for p := abs; ; p = filepath.Dir(p) {
		above = append(above, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	for i := len(above) - 1; i > 0; i-- {
		p := above[i]
		if resolved, err := filepath.EvalSymlinks(p); p != top && p != trunk && (err != nil || resolved != trunk) {
			continue
		}
		if r, err := filepath.Rel(p, abs); err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return r, p
		}
	}
	return "", ""
}
