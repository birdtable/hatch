package leak

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
)

// publicTextDir is the folder of the shared public-text check, a checkout of birdtable/ci at PatternsSHA
// (its public-text folder), which CI names and a person may. A run without it skips: CI holds it set, and fails
// the job when it is not.
const publicTextDir = "HATCH_PUBLIC_TEXT_DIR"

func sharedDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(publicTextDir)
	if dir == "" {
		t.Skipf("%s names the public-text folder of birdtable/ci at %s; CI sets it", publicTextDir, PatternsSHA) //nolint:forbidigo // on daily.yml's allow-list: it runs only under gates parity, which sets the folder
	}
	return dir
}

// The embedded patterns are the shared file's, byte for byte: one list, one behaviour.
//
// What it costs when this fails: hatch leak refuses or passes what the pull request's public-text check does not.
func TestThePatternsAreTheSharedFilesAtThePinnedCommit(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile(filepath.Join(sharedDir(t), "patterns.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, patternsJSON) {
		t.Errorf("internal/leak/patterns.json differs from birdtable/ci's public-text/patterns.json at %s: copy it and move PatternsSHA", PatternsSHA)
	}
}

// On a corpus that holds each class and its allowed forms, the Go scanner and the shared check.mjs find the same
// hits at the same lines, so regexp2's reading of the patterns is JavaScript's.
//
// What it costs when this fails: a pattern one reads and the other does not lets a leak past the push, or refuses
// text the pull request accepts.
func TestTheGoScannerFindsWhatTheSharedCheckFinds(t *testing.T) {
	t.Parallel()
	dir := sharedDir(t)
	raw, err := os.ReadFile(filepath.Join("testdata", "corpus.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The corpus is written with a ! inside each word the check refuses, so the file holds none of them.
	corpus := strings.ReplaceAll(string(raw), "!", "")
	file := filepath.Join(t.TempDir(), "corpus.txt")
	if err := os.WriteFile(file, []byte(corpus), 0o600); err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is not on PATH: %v", err)
	}
	res, err := proc.Run(t.Context(), proc.Cmd{Path: node, Args: []string{filepath.Join("testdata", "parity.mjs"), dir, file}, Env: os.Environ(), Dir: ".", Timeout: time.Minute, MaxOutput: 1 << 24, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 {
		t.Fatalf("parity.mjs: %v, exit %d\n%s", err, res.Code, res.Stderr)
	}
	out := res.Stdout
	var got []string
	for _, binary := range []bool{false, true} {
		hs, err := scanAs(mustClasses(t), corpus, binary)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hs {
			prefix := ""
			if binary {
				prefix = "binary "
			}
			got = append(got, fmt.Sprintf("%s%d %s", prefix, h.line, h.cls.name))
		}
	}
	if g, w := strings.Join(got, "\n"), strings.TrimSpace(string(out)); g != w {
		t.Errorf("Go found\n%s\nthe shared check found\n%s", g, w)
	}
	if len(got) < 8 {
		t.Errorf("the corpus yields %d hits, want the classes it holds", len(got))
	}
}
