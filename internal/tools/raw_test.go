package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rawPins is a pins file with one raw row for testPlatform: raw, url and sha256, and any extra lines.
func rawPins(url, sha, extra string) string {
	return "tools:\n  - id: zizmor\n    from: release\n    platforms:\n      " + testPlatform + ":\n" +
		"        raw: true\n        url: " + url + "\n        sha256: " + sha + "\n" + extra
}

// A raw pin's download is the program: with the right sha256 it is placed under the system's name,
// executable, and check is green with no request made.
func TestARawPinPlacesAnExecutableProgram(t *testing.T) {
	s := serve(t, map[string][]byte{"/zizmor-linux-amd64": []byte(program)})
	j := setup(t, s, false, rawPins(s.URL+"/zizmor-linux-amd64", sum([]byte(program)), ""), "zizmor")
	if code, out, errOut := runJob(t, j); code != exitGreen || !strings.Contains(out, "placed "+programName()) {
		t.Fatalf("fetch: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	got, err := os.ReadFile(filepath.Join(j.bin, programName()))
	if err != nil || string(got) != program {
		t.Fatalf("placed %q, %v", got, err)
	}
	hits := s.hits.Load()
	// check reads the placed file as it does an unpacked one, its run bit included.
	j.check = true
	if code, _, errOut := runJob(t, j); code != exitGreen {
		t.Fatalf("check: code %d, stderr %q", code, errOut)
	}
	if s.hits.Load() != hits {
		t.Fatalf("check made %d requests", s.hits.Load()-hits)
	}
}

// A raw download that is not the pinned sha256 places nothing.
func TestARawPinWithAWrongSHA256PlacesNothing(t *testing.T) {
	s := serve(t, map[string][]byte{"/zizmor": []byte(program)})
	j := setup(t, s, false, rawPins(s.URL+"/zizmor", strings.Repeat("0", 64), ""), "zizmor")
	if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "the program has sha256") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	assertNothingPlaced(t, j)
}

// A raw pin has no archive to hash or to take a member from: either key is refused, empty or not,
// before any request.
func TestARawPinWithArchiveOrMemberIsRefused(t *testing.T) {
	s := serve(t, map[string][]byte{"/zizmor": []byte(program)})
	for name, extra := range map[string]string{
		"archive":       "        archive: " + sum([]byte(program)) + "\n",
		"member":        "        member: zizmor\n",
		"empty archive": "        archive: \"\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			j := setup(t, s, false, rawPins(s.URL+"/zizmor", sum([]byte(program)), extra), "zizmor")
			if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "archive and member are refused") {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
			assertNothingPlaced(t, j)
		})
	}
	if s.hits.Load() != 0 {
		t.Fatalf("a refused raw pin made %d requests", s.hits.Load())
	}
}

// A url that names no archive is still refused unless the pin says raw: it is never guessed.
func TestAURLWithNoArchiveSuffixAndNoRawIsRefused(t *testing.T) {
	s := serve(t, map[string][]byte{"/zizmor": []byte(program)})
	j := setup(t, s, false, pinsYAML(rightRow("zizmor")(s.URL+"/zizmor", []byte(program))), "zizmor")
	if code, _, errOut := runJob(t, j); code != exitRed || !strings.Contains(errOut, "neither a .tar.gz nor a .zip") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if s.hits.Load() != 0 {
		t.Fatalf("a refused pin made %d requests", s.hits.Load())
	}
	assertNothingPlaced(t, j)
}
