package leak

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/secrets"
)

// A first push is the one to a repository that holds nothing yet: it has no base ref to measure from, and none to
// take a pin or a config from. It is known by asking the remote, never by a flag, and everything reachable from the
// pushed commit is read.

// defaultBase is the base ref of a run that names none, and the only one a first push is looked for under.
const defaultBase = "refs/remotes/origin/main"

// ownMod and ownSum are hatch's own gitleaks pin, byte for byte tools/gitleaks.mod and tools/gitleaks.sum, which a
// test holds. A first push is scanned with it: the pushed tree's pin is one nobody has reviewed.
var (
	//go:embed gitleaks.mod
	ownMod []byte
	//go:embed gitleaks.sum
	ownSum []byte
)

// firstConfig is the config of a first push's secrets step: gitleaks' default rules, with the generic key rule off
// for a module checksum line of a tools/*.sum file. The defaults leave go.sum itself unread; the sum file of a modfile
// under tools/ holds the same lines under another name.
const firstConfig = `[extend]
useDefault = true

[[allowlists]]
description = "A module checksum line is a hash, which the generic key rule reads as a key"
targetRules = ["generic-api-key"]
condition = "AND"
paths = ['''^tools/[^/]+\.sum$''']
regexTarget = "line"
regexes = ['''^\s*[^\s"'=:]+ v[^\s"'=:]+ h1:[A-Za-z0-9+/]{43}=\s*$''']
`

// firstNote is what the report says of a push read as a first push.
const firstNote = "hatch leak: first push: origin holds no ref, so every commit reachable from the pushed commit is read, " +
	"every hooks file as new, and secrets under the first-push rules: hatch's own gitleaks pin, gitleaks' default rules, " +
	"no config of the push, and no generic-key finding on a module checksum line of a tools/*.sum file"

// emptyOrigin says whether this is a first push: the base ref names no commit here, and origin, asked now, holds no
// ref at all. An origin that cannot be asked is an error, since what it holds is then unknown.
func (r *runner) emptyOrigin() (bool, error) {
	if r.baseRef != defaultBase {
		return false, nil
	}
	return gitrun.EmptyOrigin(r.ctx, r.git, r.top, r.baseRef)
}

// change is one diff the public-text and names steps read: head over base, and where is how a hit names it, empty
// for a pushed range.
type change struct {
	base, head, where string
	root              bool // head is a root commit, and base is the empty tree
}

// changes is what to diff for a span: its net diff, or on a first push each commit of its history over its first
// parent, a root over the empty tree, so that a line added by one commit and removed by a later one is still read.
// A merge's other parents are commits of the history and are read as their own.
func (r *runner) changes(s span) ([]change, error) {
	if !r.first {
		return []change{{base: s.base, head: s.head}}, nil
	}
	entries, err := r.git.R.Log(r.ctx, r.top, "", s.head)
	if err != nil {
		return nil, fmt.Errorf("the history cannot be read: %v", gitrun.Bare(err))
	}
	var all []change
	// Log answers each commit after its parents; the check reads newest first, as git log did.
	for _, e := range slices.Backward(entries) {
		if !full(e.ID) {
			return nil, errors.New("git log wrote a record the check cannot read")
		}
		c := change{base: s.base, head: e.ID, where: "commit " + e.ID + ", "}
		if len(e.Parents) > 0 {
			c.base = e.Parents[0]
		} else {
			c.root = true
		}
		all = append(all, c)
	}
	return all, nil
}

// emptyBase is the base of a first push: the repository's empty tree, over which every file is new.
func (r *runner) emptyBase() (string, error) {
	return secrets.EmptyTree(r.ctx, r.git, r.top)
}

// ownPin writes hatch's own pin into dir as go.mod and go.sum.
func ownPin(dir string) error {
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), ownMod, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "go.sum"), ownSum, 0o600)
}

// defaultsConfig is gitleaks' default rules, named: with no --config gitleaks takes the work tree's
// .gitleaks.toml, which under AllowRulesVar may be the pushed one.
const defaultsConfig = `[extend]
useDefault = true
`

// secretsConfigProblem is why path is no value for --secrets-config, or "" for none named or a slash path of the
// tree: not absolute, no .. or . part, no backslash or NUL byte.
func secretsConfigProblem(p string) string {
	if p == "" {
		return ""
	}
	if strings.Contains(strings.ToLower(p), "gitleaks.toml") {
		return "--secrets-config names a file whose name holds gitleaks.toml, which gitleaks's default allow-list skips unread: name it another way: " + strconv.Quote(p)
	}
	if strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "--secrets-config names a slash path below the work tree's top (no leading /, no . or .. part, no backslash): " + strconv.Quote(p)
	}
	return ""
}

// scanConfig writes the scan's config into dir and returns its path: the first-push rules, or the base ref's, or,
// under AllowRulesVar with a base ref that holds none, the defaults.
func (r *runner) scanConfig(dir string) (string, error) {
	text := firstConfig
	if !r.first && r.secretsConfig != "" {
		return r.namedConfig(dir)
	}
	if !r.first {
		p, err := r.baseConfig(dir)
		if err != nil || p != "" || !r.rules {
			return p, err
		}
		text = defaultsConfig
	}
	p := filepath.Join(dir, "gitleaks.toml")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// namedConfig writes the base ref's copy of the file --secrets-config names into dir and returns its path. As
// baseConfig does for the root file, it is read from the ref's objects as a blob, whatever the span's own base is,
// so a branch already on the remote cannot widen it in one push for the next to be scanned by. A name that is a link
// or under one in the work tree, a ref that holds no regular file there, and an [extend] path are red.
func (r *runner) namedConfig(dir string) (string, error) {
	walk := r.top
	for part := range strings.SplitSeq(r.secretsConfig, "/") {
		walk = filepath.Join(walk, part)
		if info, err := os.Lstat(walk); err != nil {
			return "", fmt.Errorf("--secrets-config %s cannot be read: %w", r.secretsConfig, err)
		} else if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("--secrets-config %s is, or is under, a link (%s): the rules are the base ref's own copy, and a link is never followed to another file", r.secretsConfig, part)
		}
	}
	listing, err := r.git.Tree(r.ctx, r.top, r.baseRef, r.secretsConfig, false)
	if err != nil || (!strings.HasPrefix(listing, "100644 blob ") && !strings.HasPrefix(listing, "100755 blob ")) {
		return "", fmt.Errorf("--secrets-config %s: %s holds no regular file there, and the rules are the base ref's own copy, so a file a push adds, or turns into a link, is not read", r.secretsConfig, r.baseRef)
	}
	text, err := r.git.Blob(r.ctx, r.top, r.baseRef+":"+r.secretsConfig)
	if err != nil {
		return "", fmt.Errorf("--secrets-config %s: %s has a file there that cannot be read", r.secretsConfig, r.baseRef)
	}
	if err := secrets.NoExtendPath([]byte(text)); err != nil {
		return "", fmt.Errorf("--secrets-config %s: %s has a file there that is refused: %w", r.secretsConfig, r.baseRef, err)
	}
	p := filepath.Join(dir, "named-secrets.toml")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		return "", fmt.Errorf("--secrets-config %s cannot be written: %w", r.secretsConfig, err)
	}
	return p, nil
}
