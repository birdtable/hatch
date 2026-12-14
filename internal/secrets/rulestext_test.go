package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A push that changes the root .gitleaks.toml is no refusal when a --config
// names the rules that scan it: an allow-list entry added to the file passes,
// and the file's pushed text is scanned as any text is, since gitleaks's
// default allow-list would skip a path holding gitleaks.toml unread.
//
// What it costs when this fails: a repository can never add an allow-list
// entry through the hook, or a secret is committed inside its own rules file.
func TestAChangeOfTheRootRulesFileIsScannedAsTextAndIsNoRefusal(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	for name, outside := range map[string]bool{"a config outside the tree, as the base's copy": true, "the root file itself named": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": baseRules})
			config := filepath.Join(dir, ".gitleaks.toml")
			if outside {
				config = filepath.Join(t.TempDir(), "gitleaks.toml")
				if err := os.WriteFile(config, []byte(baseRules), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			scan := func() (int, string) {
				code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", config, "--range", "HEAD~1..HEAD")
				return code, out + errb
			}
			commit(t, dir, "an entry", map[string]string{".gitleaks.toml": baseRules + "\n[[allowlists]]\npaths = ['''docs/.*''']\n"})
			if code, got := scan(); code != 0 {
				t.Errorf("an allow-list entry added to .gitleaks.toml: exit %d, want 0:\n%s", code, got)
			}
			commit(t, dir, "a secret", map[string]string{".gitleaks.toml": baseRules + "# token = " + tokenForTest(t) + "\n"})
			if code, got := scan(); code != 1 || !strings.Contains(got, "found a secret") {
				t.Errorf("a secret put inside .gitleaks.toml: exit %d, want 1 for the finding:\n%s", code, got)
			}
			commit(t, dir, "an extend", map[string]string{".gitleaks.toml": "[extend]\npath = \"other.toml\"\n"})
			if code, got := scan(); code != 1 || !strings.Contains(got, "extend") {
				t.Errorf("an [extend] path added to .gitleaks.toml: exit %d, want 1 by name:\n%s", code, got)
			}
		})
	}
}

// Only what a push adds to the root .gitleaks.toml is scanned as text: a key-shaped line already in the base's copy
// and left as it is passes, and a changed comment passes, while a line the push adds that
// gitleaks reads as a secret is still refused.
//
// What it costs when this fails: a repository whose rules file names a key-shaped token can never change that file
// through the hook, or a secret added to the rules file is let by.
func TestAKeyShapedLineAlreadyInTheRulesFileIsNotScannedAgain(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	const keyLine = "# key\":\"exhaustruct_v5\"\n"
	dir := repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": baseRules + keyLine})
	config := filepath.Join(t.TempDir(), "gitleaks.toml")
	if err := os.WriteFile(config, []byte(baseRules), 0o600); err != nil {
		t.Fatal(err)
	}
	scan := func() (int, string) {
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", config, "--range", "HEAD~1..HEAD")
		return code, out + errb
	}
	commit(t, dir, "a comment", map[string]string{".gitleaks.toml": baseRules + "# a note\n" + keyLine})
	if code, got := scan(); code != 0 {
		t.Errorf("a comment added beside a key-shaped line already on main: exit %d, want 0:\n%s", code, got)
	}
	commit(t, dir, "a secret", map[string]string{".gitleaks.toml": baseRules + "# a note\n" + keyLine + "# token = " + tokenForTest(t) + "\n"})
	if code, got := scan(); code != 1 || !strings.Contains(got, "found a secret") {
		t.Errorf("a secret added beside a key-shaped line already on main: exit %d, want 1 for the finding:\n%s", code, got)
	}
}
