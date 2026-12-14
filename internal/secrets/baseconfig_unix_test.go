//go:build unix

package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A push that turns the --config file into a link to another file the base holds is red: the base's own copy
// of the config is what scans, and a link is never followed to a different file's rules.
//
// What it costs when this fails: a push points the rules at a file of main that holds no rules, and what it adds
// is scanned by nothing.
func TestAConfigThatThePushMadeALinkToAnotherFileIsRed(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	dir := repo(t, map[string]string{"a.txt": "nothing here\n", "rules.toml": baseRules, "other.toml": "title = \"no rules\"\n"})
	named := filepath.Join(dir, "rules.toml")
	if err := os.Remove(named); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.toml", named); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "the config becomes a link", map[string]string{"b.txt": "word = FORBIDDEN-123456\n"})
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", named, "--range", "HEAD~1..HEAD")
	if code != 1 || !strings.Contains(out+errb, "link") {
		t.Errorf("a config made a link to another file: exit %d, want 1 naming the link:\n%s%s", code, out, errb)
	}
}

// A push that turns a folder of the --config path into a link to another folder of the base is red: the base's
// file at the name as written is the rules, and a link in the path is never followed to a same-named file.
//
// What it costs when this fails: a push points the config's folder at a testdata folder of main whose
// rules.toml holds no rules, and what it adds is scanned by nothing.
func TestAConfigsFolderThatThePushMadeALinkToAnotherFolderIsRed(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	dir := repo(t, map[string]string{"a.txt": "nothing here\n", "conf/rules.toml": baseRules, "testdata/rules.toml": "title = \"no rules\"\n"})
	if err := os.RemoveAll(filepath.Join(dir, "conf")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("testdata", filepath.Join(dir, "conf")); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "the config's folder becomes a link", map[string]string{"b.txt": "word = FORBIDDEN-123456\n"})
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", filepath.Join(dir, "conf", "rules.toml"), "--range", "HEAD~1..HEAD")
	if code != 1 || !strings.Contains(out+errb, "link") {
		t.Errorf("a config's folder made a link: exit %d, want 1 naming the link:\n%s%s", code, out, errb)
	}
}
