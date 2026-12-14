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
// reason the run is red, or "".
//
// A range or a staged change never reads its own rules: each --config that is
// a file of the work tree is replaced by a copy of the file as the base of rng
// holds it, and a base with no such file is red. A file of the tree that an
// outside --config extends is held, as it was before.
func scanConfigs(ctx context.Context, g gitrun.Git, top, rng string, cfgs []string, fromBase bool) (passes []string, frozen []fs.FileInfo, cleanup func() error, reason string) {
	cleanup = func() error { return nil }
	passes = cfgs
	if len(passes) == 0 {
		passes = []string{""}
	}
	if !fromBase {
		return passes, nil, cleanup, ""
	}
	held, reason := heldConfigs(top, cfgs)
	if reason == "" {
		reason = extendsAPath(top, held[len(cfgs):])
	}
	if reason != "" {
		return nil, nil, cleanup, reason
	}
	base, _, _ := strings.Cut(rng, "..")
	copies, cleanup, reason := baseCopies(ctx, g, top, base, cfgs)
	if reason != "" {
		return nil, nil, cleanup, reason
	}
	if len(cfgs) > 0 {
		passes = copies
	}
	return passes, configFiles(held[len(cfgs):]), cleanup, ""
}

// baseCopies is each of cfgs, or for one that is a file of the work tree top a
// copy of the file as the commit base holds it, kept in a folder of its own
// that cleanup removes. A reason is why a copy cannot be made: the base holds
// no such file, or one that extends another by path.
func baseCopies(ctx context.Context, g gitrun.Git, top, base string, cfgs []string) (copies []string, cleanup func() error, reason string) {
	cleanup = func() error { return nil }
	root, err := os.Stat(top)
	if err != nil {
		return nil, cleanup, fmt.Sprintf("the work tree cannot be read: %v", gitrun.Bare(err))
	}
	var folder string
	for _, c := range cfgs {
		if !inTree(root, c) {
			copies = append(copies, c)
			continue
		}
		body, reason := baseBlob(ctx, g, top, base, c)
		if reason != "" {
			return nil, cleanup, reason
		}
		if err := NoExtendPath([]byte(body)); err != nil {
			return nil, cleanup, fmt.Sprintf("--config %s, as the base holds it, extends a path, and a range or a staged change could loosen what it extends: %v", c, err)
		}
		if folder == "" {
			if folder, err = os.MkdirTemp("", "hatch-secrets-"); err != nil {
				return nil, cleanup, "a copy of the base's config cannot be made: " + gitrun.Bare(err).Error()
			}
			cleanup = func() error { return os.RemoveAll(folder) }
		}
		// Each copy has a folder of its own, so two configs of one name do not meet.
		dir, err := os.MkdirTemp(folder, "c")
		if err != nil {
			return nil, cleanup, "a copy of the base's config cannot be made: " + gitrun.Bare(err).Error()
		}
		kept := filepath.Join(dir, filepath.Base(c))
		if err := os.WriteFile(kept, []byte(body), 0o600); err != nil {
			return nil, cleanup, "a copy of the base's config cannot be made: " + gitrun.Bare(err).Error()
		}
		copies = append(copies, kept)
	}
	return copies, cleanup, ""
}

// baseBlob is the file config names, a path in the work tree top, as the commit
// base holds it, or the reason the base holds none.
func baseBlob(ctx context.Context, g gitrun.Git, top, base, config string) (body, reason string) {
	abs, err := filepath.Abs(config)
	if err != nil {
		return "", "the config path cannot be resolved: " + gitrun.Bare(err).Error()
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", fmt.Sprintf("--config %s cannot be read: %v", config, gitrun.Bare(err))
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Sprintf("--config %s is a link: a range or a staged change reads the base's own copy of the rules, and never follows a link to another file", config)
	}
	// The folder is resolved, the last name never.
	folder, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Sprintf("--config %s cannot be read: %v", config, gitrun.Bare(err))
	}
	end := filepath.Join(folder, filepath.Base(abs))
	trunk, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", fmt.Sprintf("the work tree cannot be read: %v", gitrun.Bare(err))
	}
	rel, err := filepath.Rel(trunk, end)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Sprintf("--config %s is in the work tree, but its place there cannot be told, so the base's copy cannot be read", config)
	}
	if base == "" {
		return "", fmt.Sprintf("--config %q is in the work tree, and what is scanned has no base that holds it: a range or a staged change reads the rules of its base alone", filepath.ToSlash(rel))
	}
	listing, err := g.Tree(ctx, top, base, filepath.ToSlash(rel), false)
	if err != nil || (!strings.HasPrefix(listing, "100644 blob ") && !strings.HasPrefix(listing, "100755 blob ")) {
		return "", fmt.Sprintf("--config %q is in the work tree, and the base %s holds no regular file there: a range or a staged change reads the rules of its base alone, so a config it adds, or turns into a link, is not read", filepath.ToSlash(rel), base)
	}
	body, err = g.Blob(ctx, top, base+":"+filepath.ToSlash(rel))
	if err != nil {
		return "", fmt.Sprintf("--config %q is in the work tree, and the base %s holds no such file: a range or a staged change reads the rules of its base alone, so a config it adds is not read", filepath.ToSlash(rel), base)
	}
	return body, ""
}
