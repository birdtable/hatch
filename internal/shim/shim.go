// Package shim is the pre-push hook hatch ships: a fixed file a library commits as hooks/pre-push, which runs
// the hatch its tools/hatch.mod pins, so what a push check does is changed by moving the pin and never by
// editing a hook.
//
// The shim runs the hatch of the pushed checkout's own pin. Before go runs anything it refuses what would run
// other code under that name: a vendor folder, a replace in the pin, and a github.com/birdtable module there
// that is quoted or not at a release. CheckPin holds the pin to releases again, for hatch hook pre-push and
// hatch leak.
// It then refuses a tools/hatch.mod or tools/hatch.sum that is not origin/main's, so a branch never picks its own
// check (so does a push with no origin/main, or a main with no pin). A pin or sum that differs passes only as an
// upgrade: no replace, no directive but module, go, require and tool, hatch named once, hatch newer than main's, its two
// sum lines the ones the public checksum database gives (asked with the person's own GONOSUMDB and the like cleared), and
// every version a plain release or, for one with a suffix such as a pseudo-version, the version the new hatch's own go.mod
// requires of that same module. HATCH_ALLOW_HOOKS=1, the person's own grant, passes a pin that is no verified upgrade
// (not a replace, a vendor folder or a github.com/birdtable module at a version that is no release).
//
// Built on: the standard library, and golang.org/x/mod's modfile, module and semver.
// Adds: the shim's text and its SHA-256, and what a pin of hatch must be for the shim to be trusted.
// Configured by: nothing. A library that needs another hook text writes its own, and hatch leak treats it as any
// other change under hooks/.
package shim

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// Text is the shim, byte for byte.
//
//go:embed pre-push.sh
var Text string

const (
	// SHA256 is the SHA-256 of Text, in hex, as a release's notes give it.
	SHA256 = "f1663c4c0b7bbb8d00ace7fe6a45a9b8fbbdcf0aaefe8bddc07e1079e81f40cd"
	// Path is where a library commits the shim, from the top of its tree, and Mode the mode it is committed with.
	Path = "hooks/pre-push"
	Mode = "100755"
	// PinPath is the modfile the shim runs hatch from, and SumPath its sum file.
	PinPath = "tools/hatch.mod"
	SumPath = "tools/hatch.sum"

	// libraries begins the path of every module that must be pinned at a release, hatch among them.
	libraries   = "github.com/birdtable/"
	hatchModule = libraries + "hatch"
)

// CheckPin is the version of hatch the modfile pins, or why the shim is not to be trusted with it: a replace
// (of any module), no tool line for hatch's command, no require of hatch, or a require of any
// github.com/birdtable module (in any letter case), hatch or another, at a version that is not a release. go builds
// hatch with the versions the modfile selects, so another library raised there is code in the push check. A release is a tagged
// vX.Y.Z: a pseudo-version names a commit no tag vouches for, and a pre-release is not one. That a release's
// bytes are the ones first published is go's check, against the sum file.
//
// It does not judge the version of any other module, nor which release of a library is selected. It runs in the
// build it judges, so it is the second line: the shim refuses an unreleased birdtable module before that build.
func CheckPin(body []byte) (string, error) {
	f, err := modfile.Parse(PinPath, body, nil)
	if err != nil {
		return "", fmt.Errorf("%s cannot be read: %w", PinPath, err)
	}
	if len(f.Replace) > 0 {
		return "", fmt.Errorf("%s holds a replace: a pin is a version, not a path or another module", PinPath)
	}
	tool := false
	for _, t := range f.Tool {
		tool = tool || t.Path == hatchModule+"/cmd/hatch"
	}
	if !tool {
		return "", fmt.Errorf("%s has no tool line for %s/cmd/hatch", PinPath, hatchModule)
	}
	version := ""
	for _, r := range f.Require {
		// In any letter case, as the shim reads the owner: GitHub serves it in each.
		if p := r.Mod.Path; len(p) < len(libraries) || !strings.EqualFold(p[:len(libraries)], libraries) {
			continue
		}
		v := r.Mod.Version
		if semver.Canonical(v) != v || semver.Prerelease(v) != "" || module.IsPseudoVersion(v) {
			return "", fmt.Errorf("%s pins %s at %s, which is no release: pin a tag vX.Y.Z", PinPath, r.Mod.Path, v)
		}
		if r.Mod.Path == hatchModule {
			version = v
		}
	}
	if version == "" {
		return "", errors.New(PinPath + " does not require " + hatchModule)
	}
	return version, nil
}
