package leak

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	if _, err := r.git.Out(r.ctx, r.top, "rev-parse", "--verify", "--quiet", r.baseRef+"^{commit}"); err == nil {
		return false, nil
	}
	res, err := r.git.Remote(r.ctx, r.top, "ls-remote", "origin")
	if err == nil && res.Code != 0 {
		err = fmt.Errorf("git ls-remote exited %d", res.Code)
	}
	if err != nil {
		return false, fmt.Errorf("%s is no commit, and origin could not be asked whether it is empty: %v", r.baseRef, gitrun.Bare(err))
	}
	return strings.TrimSpace(string(res.Stdout)) == "", nil
}

// change is one diff the public-text and names steps read: head over base, and where is how a hit names it, empty
// for a pushed range.
type change struct{ base, head, where string }

// changes is what to diff for a span: its net diff, or on a first push each commit of its history over its first
// parent, a root over the empty tree, so that a line added by one commit and removed by a later one is still read.
// A merge's other parents are commits of the history and are read as their own.
func (r *runner) changes(s span) ([]change, error) {
	if !r.first {
		return []change{{base: s.base, head: s.head}}, nil
	}
	out, err := r.git.Out(r.ctx, r.top, "log", "--no-show-signature", "--format=%H %P", s.head)
	if err != nil {
		return nil, fmt.Errorf("the history cannot be read: %v", gitrun.Bare(err))
	}
	var all []change
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		ids := strings.Fields(line)
		if len(ids) == 0 || !full(ids[0]) {
			return nil, errors.New("git log wrote a record the check cannot read")
		}
		c := change{base: s.base, head: ids[0], where: "commit " + ids[0] + ", "}
		if len(ids) > 1 {
			c.base = ids[1]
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

// scanConfig writes the scan's config into dir and returns its path: the first-push rules, or the base ref's, or,
// under AllowRulesVar with a base ref that holds none, the defaults.
func (r *runner) scanConfig(dir string) (string, error) {
	text := firstConfig
	if !r.first {
		p, err := r.baseConfig(dir)
		if err != nil || p != "" || r.rules || !r.rules {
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
