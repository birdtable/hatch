package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gittest"
)

// noted makes a repository whose second commit adds note.txt with a listed name, under config, and returns the folder,
// the refs variable and the names list's variable.
func noted(t *testing.T, config ...string) (dir, refs, list string) {
	t.Helper()
	dir = t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	for _, c := range config {
		key, value, _ := strings.Cut(c, "=")
		git(t, dir, "config", key, value)
	}
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	base := git(t, dir, "rev-parse", "HEAD")
	dated(t, dir, "zorkmid here\n")
	git(t, dir, "add", "note.txt")
	git(t, dir, "commit", "-q", "-m", "note")
	return dir, RefsVar + "=" + git(t, dir, "rev-parse", "HEAD") + ":" + base, "NAMES_FILE=" + namesFile(t)
}

// dated writes note.txt in place and gives it one old time.
func dated(t *testing.T, dir, text string) {
	t.Helper()
	p := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
}

// The names step reads the commit's own object, whatever the work tree holds.
//
// What it costs when this fails: a push publishes a listed name that the check did not read.
func TestAPushedNameIsReadFromTheObjectNotTheWorkTree(t *testing.T) {
	t.Parallel()
	for _, config := range []string{"core.trustctime=false", "core.checkStat=minimal"} {
		t.Run(config, func(t *testing.T) {
			t.Parallel()
			dir, refs, list := noted(t, config)
			dated(t, dir, "nothing here\n")
			if status := git(t, dir, "status", "--porcelain"); status != "" {
				t.Fatalf("the work tree is not as the row needs it: %q", status)
			}
			code, out, errb := stepped(t, dir, []string{"names"}, refs, list)
			if code != 1 || !strings.Contains(out, "names refused") || !strings.Contains(errb, "note.txt, line 1") {
				t.Errorf("exit %d, want the name in note.txt refused\n%s%s", code, out, errb)
			}
		})
	}
}

// A blob the clone does not hold fails the check, with git's words, though the work tree holds the file.
//
// What it costs when this fails: a push passes with a file nothing read from its commit.
func TestAMissingBlobFailsTheCheck(t *testing.T) {
	t.Parallel()
	dir, refs, list := noted(t)
	blob := git(t, dir, "rev-parse", "HEAD:note.txt")
	if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	code, out, errb := stepped(t, dir, []string{"names"}, refs, list)
	if code != 2 || !strings.Contains(errb, "fatal: unable to read "+blob) {
		t.Errorf("exit %d, want 2 and git's words for %s\n%s%s", code, blob, out, errb)
	}
}
