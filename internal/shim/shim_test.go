package shim

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

// The shim's bytes are what the hash says, with line feeds alone.
//
// What it costs when this fails: the release notes name a hash no committed hook has.
func TestTheShimIsTheBytesItsHashNames(t *testing.T) {
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(Text))); got != SHA256 {
		t.Errorf("the shim's SHA-256 is %s, and the constant says %s", got, SHA256)
	}
	if strings.Contains(Text, "\r") || !strings.HasPrefix(Text, "#!/bin/sh\n") {
		t.Errorf("the shim is not an sh script with line feeds alone: %q", Text)
	}
}

const (
	head    = "module example.com/lib/tools/hatch\n\ngo 1.27\n\n"
	tool    = "tool github.com/birdtable/hatch/cmd/hatch\n\n"
	release = "require github.com/birdtable/hatch v0.14.0\n"
)

// A release pin is read, alone or in a block beside other requires. A pseudo-version of a module outside
// birdtable is taken: hatch's own releases require some.
//
// What it costs when this fails: every push of a library on the shim is refused.
func TestAReleasePinIsAccepted(t *testing.T) {
	for name, body := range map[string]string{
		"one line": head + tool + release,
		"a block": head + tool + "require (\n\tgithub.com/birdtable/go-proc v0.21.0 // indirect\n\tgithub.com/birdtable/hatch v0.14.0 // indirect\n" +
			"\tgithub.com/power-devops/perfstat v0.0.0-20260805114148-88456608a4f6 // indirect\n)\n",
	} {
		if v, err := CheckPin([]byte(body)); err != nil || v != "v0.14.0" {
			t.Errorf("%s: %q, %v", name, v, err)
		}
	}
}

// A pin that is not a release of hatch's own command is refused, saying why.
//
// What it costs when this fails: a branch moves the push check to code no release vouches for, and it passes.
func TestAPinThatIsNoReleaseIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ body, why string }{
		"a pseudo-version":           {head + tool + "require github.com/birdtable/hatch v0.11.1-0.20261130163556-3abcedc467a5\n", "no release"},
		"a pre-release":              {head + tool + "require github.com/birdtable/hatch v0.14.0-rc.1\n", "no release"},
		"a library's pseudo-version": {head + tool + release + "require github.com/birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // indirect\n", "no release"},
		"a library's pre-release":    {head + tool + release + "require github.com/birdtable/go-files v0.17.0-rc.1 // indirect\n", "no release"},
		"an owner in another case":   {head + tool + release + "require github.com/Birdtable/go-proc v0.24.1-0.20261130163556-3abcedc467a5 // indirect\n", "no release"},
		"another case, pre-release":  {head + tool + release + "require github.com/BIRDTABLE/go-files v0.17.0-rc.1 // indirect\n", "no release"},
		"a nested module's":          {head + tool + "require github.com/birdtable/go-testkit/taskfile v0.1.2-0.20261130163556-3abcedc467a5\n" + release, "no release"},
		"a replace by a path":        {head + tool + release + "replace github.com/birdtable/hatch => ../hatch\n", "replace"},
		"a replace by a module":      {head + tool + release + "replace github.com/birdtable/hatch v0.14.0 => example.com/hatch v0.14.0\n", "replace"},
		"a replace of another":       {head + tool + release + "replace example.com/dep => ../dep\n", "replace"},
		"another tool":               {head + "tool example.com/other/cmd/hatch\n\n" + release, "no tool line"},
		"no require":                 {head + tool, "does not require"},
		"no modfile":                 {"nonsense (\n", "cannot be read"},
	} {
		if v, err := CheckPin([]byte(c.body)); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %q, %v; want a refusal saying %q", name, v, err, c.why)
		}
	}
}
