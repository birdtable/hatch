package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	baseRules  = "[extend]\nuseDefault = true\n\n[[rules]]\nid = \"forbidden\"\ndescription = \"a word of the base's own\"\nregex = '''FORBIDDEN-[0-9]{6}'''\n"
	allowAllTo = "[extend]\nuseDefault = true\n\n[[allowlists]]\npaths = ['''.*''']\n"
)

// A push that changes the --config file is scanned with the base's copy of it,
// never the pushed one: a rule of the base still finds its text, an allow-list
// the push brings exempts nothing of the same push, and a harmless change of the
// file is no reason for red.
//
// What it costs when this fails: a push allow-lists its own secret in the rules
// that scan it, or the base's rules are dropped by the push that reads them.
func TestARangeScansWithTheBaseConfigAndNeverThePushedOne(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	setup := func() (dir, named string) {
		dir = repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": baseRules})
		return dir, filepath.Join(dir, ".gitleaks.toml")
	}
	scan := func(dir, named string, mode ...string) (int, string) {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir, "--config", named}, mode...)...)
		return code, out + errb
	}

	// A pushed allow-list exempts nothing of the same push.
	dir, named := setup()
	commit(t, dir, "allow all and a token", map[string]string{".gitleaks.toml": allowAllTo, "b.txt": "token = " + tokenForTest(t) + "\n"})
	if code, got := scan(dir, named, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(got, "it found a secret") {
		t.Errorf("a pushed allow-list beside its secret: exit %d, want 1 for the finding:\n%s", code, got)
	}

	// The base's own rule still applies where the push drops it.
	dir, named = setup()
	commit(t, dir, "drop the rule", map[string]string{".gitleaks.toml": "[extend]\nuseDefault = true\n", "b.txt": "word = FORBIDDEN-123456\n"})
	if code, got := scan(dir, named, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(got, "it found a secret") {
		t.Errorf("a rule of the base that the push drops: exit %d, want 1 for the finding:\n%s", code, got)
	}

	// A change of the file that hides nothing is green.
	dir, named = setup()
	commit(t, dir, "a comment", map[string]string{".gitleaks.toml": baseRules + "# a comment\n", "b.txt": "nothing\n"})
	if code, got := scan(dir, named, "--range", "HEAD~1..HEAD"); code != 0 {
		t.Errorf("a harmless change of the rules: exit %d, want 0:\n%s", code, got)
	}

	// The staged change is read with HEAD's copy.
	dir, named = setup()
	for name, body := range map[string]string{".gitleaks.toml": allowAllTo, "b.txt": "word = FORBIDDEN-123456\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		gitT(t, dir, "add", name)
	}
	if code, got := scan(dir, named, "--staged"); code != 1 || !strings.Contains(got, "it found a secret") {
		t.Errorf("a staged allow-list beside its secret: exit %d, want 1 for the finding:\n%s", code, got)
	}

	// A --config that is a link to the file is the file.
	dir, _ = setup()
	link := filepath.Join(t.TempDir(), "config")
	if err := os.Symlink(filepath.Join(dir, ".gitleaks.toml"), link); err != nil {
		t.Skipf("this system makes no link here: %v", err)
	}
	commit(t, dir, "allow all and a token", map[string]string{".gitleaks.toml": allowAllTo, "b.txt": "token = " + tokenForTest(t) + "\n"})
	if code, got := scan(dir, link, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(got, "it found a secret") {
		t.Errorf("a pushed allow-list through a link: exit %d, want 1 for the finding:\n%s", code, got)
	}
}
