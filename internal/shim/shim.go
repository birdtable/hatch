// Package shim is the pre-push hook hatch ships: a fixed file a library commits as hooks/pre-push, which runs
// the hatch its tools/hatch.mod pins, so what a push check does is changed by moving the pin and never by
// editing a hook.
//
// The shim runs the hatch of the pushed checkout's own pin. Two things would run other code under that name, a
// vendor folder and a replace in the pin, and the shim refuses both before go runs anything. CheckPin holds the
// pin to a release, for hatch hook pre-push and hatch leak.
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
	SHA256 = "7e4abafbb32568fc2930136beac833d062554be314a9e5966603d8f098e0c994"
	// Path is where a library commits the shim, from the top of its tree, and Mode the mode it is committed with.
	Path = "hooks/pre-push"
	Mode = "100755"
	// PinPath is the modfile the shim runs hatch from, and SumPath its sum file.
	PinPath = "tools/hatch.mod"
	SumPath = "tools/hatch.sum"

	hatchModule = "github.com/birdtable/hatch"
)

// CheckPin is the version of hatch the modfile pins, or why the shim is not to be trusted with it: a replace
// (of any module), no tool line for hatch's command, no require of hatch, or a version that is not a release.
// A release is a tagged vX.Y.Z: a pseudo-version names a commit no tag vouches for, and a pre-release is not one.
// That the release's bytes are the ones first published is go's check, against the sum file.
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
		if r.Mod.Path != hatchModule {
			continue
		}
		v := r.Mod.Version
		if semver.Canonical(v) != v || semver.Prerelease(v) != "" || module.IsPseudoVersion(v) {
			return "", fmt.Errorf("%s pins %s at %s, which is no release: pin a tag vX.Y.Z", PinPath, hatchModule, v)
		}
		version = v
	}
	if version == "" {
		return "", errors.New(PinPath + " does not require " + hatchModule)
	}
	return version, nil
}
