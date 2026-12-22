package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A made-up secret in a commit message is never green in silence when the rule that reads it is kept from the
// message: an allowance by path held to that rule, its own or by targetRules, is red and names the rule, and a path
// of the rule itself is named. An allowance by path that can't match an object's id is green and unsaid.
//
// What it costs when this fails: a secret in a commit or tag message is pushed while the scan says it is clean.
func TestAnAllowanceHeldToOneRuleIsNeverSilent(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	message := "made" + "up_" + hex.EncodeToString(raw)
	const rule = "[extend]\nuseDefault = true\n\n[[rules]]\nid = \"made-up\"\nregex = '''madeup_[0-9a-f]{32}'''\nkeywords = [\"madeup_\"]\n"
	for _, c := range []struct {
		name, config string
		code         int
		said         string
	}{
		{"the rule's own allowance", rule + "[[rules.allowlists]]\npaths = ['''^[^/]+$''']\n", 1, "rule made-up"},
		{"targetRules", rule + "\n[[allowlists]]\ntargetRules = [\"made-up\"]\npaths = ['''^[^/]+$''']\n", 1, "rule made-up"},
		{"the rule's own path", rule + "path = '''\\.p12$'''\n", 0, "rule made-up"},
		{"an allowance that can't match", rule + "[[rules.allowlists]]\npaths = ['''^docs/''']\n", 1, "found a secret"},
	} {
		dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
		commit(t, dir, message, map[string]string{"b.txt": "nothing here\n"})
		cfg := filepath.Join(t.TempDir(), "rules.toml")
		if err := os.WriteFile(cfg, []byte(c.config), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", cfg, "--range", "HEAD~1..HEAD")
		got := out + errb
		if code != c.code || !strings.Contains(got, c.said) {
			t.Errorf("%s: exit %d, want %d and %q:\n%s", c.name, code, c.code, c.said, got)
		}
		if strings.Contains(got, message) {
			t.Errorf("%s: the output holds the made-up secret", c.name)
		}
	}
}
