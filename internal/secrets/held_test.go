package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/go-proc/proc"
)

// A made-up secret in a commit message is never green in silence when the rule that reads it is kept from the
// message: an allowance by path held to that rule, its own or by targetRules, is red and names the rule, and a path
// of the rule itself is named. An allowance by path that can't match an object's id is green and unsaid.
//
// What it costs when this fails: a secret in a commit or tag message is pushed while the scan says it is clean.
func TestAnAllowanceHeldToOneRuleIsNeverSilent(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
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

// The names the test binary is given to stand in for a gitleaks that does not say which rule it left unrun, and for
// one whose second run over the objects does not end well: TestMain sees them in os.Args[0].
const (
	muteName = "gitleaks-mute"
	cutName  = "gitleaks-cut"
)

// A gitleaks that ends 0 over the plant and does not say the rule was left unrun, or whose trace run over the commit
// and tag objects does not exit 0, is red: what it left unrun cannot be told.
//
// What it costs when this fails: another build, or a run cut short, passes a text one rule was kept from.
func TestARunThatCannotTellWhatWasLeftUnrunIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	for _, c := range []struct{ name, want string }{
		{muteName, "does not say which rule"},
		{cutName, "did not run to its end a second time"},
	} {
		exe := self(t)
		bin := filepath.Join(t.TempDir(), c.name+filepath.Ext(exe))
		// As gitwrap's: a link, else a copy that a child makes, so this process never holds a program open for writing.
		if os.Link(exe, bin) != nil {
			if out, err := exec.CommandContext(t.Context(), exe, copyName, bin).CombinedOutput(); err != nil { //nolint:gosec // the test binary itself
				t.Fatal(err, string(out))
			}
		}
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--config", config(t, "clean"), "--all", "--dir", dir)
		if code != 1 || !strings.Contains(out+errb, c.want) {
			t.Errorf("%s: exit %d, want 1 and %q:\n%s%s", c.name, code, c.want, out, errb)
		}
	}
}

// Only a line gitleaks itself logged for the plant counts: a build that words it another way, or a text that holds the
// words, is not taken for it.
//
// What it costs when this fails: a gitleaks that no longer says which rule it left unrun passes every text as clean.
func TestOnlyGitleaksOwnLineShowsThePlant(t *testing.T) {
	t.Parallel()
	line := "1:00PM TRC skipping file: rule allowlist allowed-path=true condition=OR path=" + plantName + " rule-id=" + plantName
	for _, c := range []struct {
		name, out string
		want      bool
	}{
		{"its line", line + "\n", true},
		{"nothing", "", false},
		{"other words", "1:00PM TRC skipped: rule allowlist path=" + plantName + " rule-id=" + plantName, false},
		{"the words inside another line", "1:00PM TRC skipping finding: low entropy finding=\"" + line + "\"", false},
	} {
		if got := plantShown(proc.Result{Stderr: []byte(c.out)}); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
