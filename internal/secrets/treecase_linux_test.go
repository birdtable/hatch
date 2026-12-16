//go:build linux

package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// caseSensitiveRepo is a repository on a case-sensitive volume with files in one commit (HATCH_CASE_SENSITIVE_DIR
// names a folder of one where the temp folder is not). Linux's volumes are case-sensitive, so where the folder is not
// one the row says so and fails: it is never skipped. The scan's own temp folder is on a case-insensitive volume
// only where TMPDIR is set so; the rows stand for that with core.ignoreCase.
func caseSensitiveRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	base := os.Getenv("HATCH_CASE_SENSITIVE_DIR")
	if base == "" {
		base = t.TempDir()
	}
	dir, err := os.MkdirTemp(base, "cs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "PROBE")); err == nil {
		t.Fatal("this row needs a case-sensitive volume, and the folder it was given is not one: set HATCH_CASE_SENSITIVE_DIR to a folder on one")
	}
	gittest.Init(t, dir, "-b", "main")
	for name, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, dir, name, body)
	}
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "c")
	return dir
}

// Two tracked names one case apart (K.txt beside k.txt, d/x.txt beside D/x.txt) are two files to --tree, whatever
// core.ignoreCase says: the edit of the one that sorts first is read, and a pair of folders is scanned and not
// refused. The rows set the key both ways in the repository, which every git of the scan must leave unread, as it
// must the probe of the scan's own folder (a repository on a case-sensitive volume, its temp folder on a
// case-insensitive one, is the case this stands for).
//
// What it costs when this fails: --tree is green on a token in K.txt, or refuses a repository with two folders one
// case apart, where the drain scans.
func TestATreeScanTellsTwoNamesOneCaseApartWhateverIgnoreCaseSays(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	for name, c := range map[string]struct {
		files map[string]string
		edit  string
	}{
		"a file":   {map[string]string{"K.txt": "one\n", "k.txt": "two\n"}, "K.txt"},
		"a folder": {map[string]string{"d/x.txt": "one\n", "D/x.txt": "two\n"}, "d/x.txt"},
	} {
		for _, ic := range []string{"true", "false"} {
			t.Run(name+" ignoreCase "+ic, func(t *testing.T) {
				t.Parallel()
				dir := caseSensitiveRepo(t, c.files)
				gitT(t, dir, "config", "core.ignoreCase", ic)
				write(t, dir, c.edit, "token = "+token+"\n")
				code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
				if code != 1 || !strings.Contains(out+errb, filepath.Base(c.edit)) {
					t.Errorf("want red for %s, got exit %d:\n%s%s", c.edit, code, out, errb)
				}
			})
		}
	}
}
