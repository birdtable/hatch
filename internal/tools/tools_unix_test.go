//go:build unix

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/go-files/filestest"
)

// A program of the pinned sha256 that is not executable is red for check, and fetch places it again,
// executable. Unix alone: Windows has no exec bit, and runs a file by its extension.
func TestAPinnedProgramNotExecutableIsRed(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	j := setup(t, s, true, pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive)), "zizmor")
	if err := os.MkdirAll(j.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	placedAt := filepath.Join(j.bin, programName())
	filestest.WriteFile(t, placedAt, []byte(program)) // 0600: the pinned bytes, no exec bit
	if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "not executable") {
		t.Fatalf("check: code %d, stderr %q", code, errOut)
	}
	j.check = false
	if code, _, errOut := runJob(t, j); code != exitGreen {
		t.Fatalf("fetch: code %d, stderr %q", code, errOut)
	}
	info, err := os.Stat(placedAt)
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("fetch placed %v, %v: want the owner's exec bit", info.Mode(), err)
	}
	j.check = true
	if code, _, errOut := runJob(t, j); code != exitGreen {
		t.Fatalf("check after fetch: code %d, stderr %q", code, errOut)
	}
}

// A link in the bin folder at the program's name is red for check, even to a file of the pinned
// sha256 that runs: the program is read without following a link.
func TestALinkAtTheProgramsNameIsRed(t *testing.T) {
	archive := tarGz(t, entry{name: "zizmor", body: program})
	s := serve(t, map[string][]byte{"/z.tar.gz": archive})
	j := setup(t, s, true, pinsYAML(rightRow("zizmor")(s.URL+"/z.tar.gz", archive)), "zizmor")
	if err := os.MkdirAll(j.bin, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(j.bin), "elsewhere")
	filestest.WriteProgram(t, target, []byte(program))
	if err := os.Symlink(target, filepath.Join(j.bin, programName())); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "is a link") {
		t.Fatalf("check: code %d, stderr %q", code, errOut)
	}
}

// A raw program is placed for its owner alone: exactly 0700.
func TestARawProgramIsPlacedWithMode0700(t *testing.T) {
	s := serve(t, map[string][]byte{"/zizmor": []byte(program)})
	j := setup(t, s, false, rawPins(s.URL+"/zizmor", sum([]byte(program)), ""), "zizmor")
	if code, _, errOut := runJob(t, j); code != exitGreen {
		t.Fatalf("fetch: code %d, stderr %q", code, errOut)
	}
	info, err := os.Stat(filepath.Join(j.bin, programName()))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("fetch placed mode %#o, want 0700", got)
	}
}
