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
