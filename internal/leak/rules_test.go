package leak

import (
	"os"
	"strings"
	"testing"
)

// The secrets step hands a changed rules file to hatch secrets, which reads it with the base's rules and scans its text, so with no
// gitleaks at all both runs go past the path with or without the switch and stop at the missing gitleaks.
//
// What it costs when this fails: the switch does nothing, or the file passes with nobody having said so.
func TestTheSecretsStepLetsTheRulesFileByOnlyUnderTheSwitch(t *testing.T) {
	t.Parallel()
	dir := repoWithConfig(t, "useDefault = true\n", "useDefault = true\n# changed\n")
	spans := []span{{base: git(t, dir, "rev-parse", "HEAD~1"), head: git(t, dir, "rev-parse", "HEAD")}}
	r := configRunner(t, dir)
	if code, line := r.scan(spans, "none-here"); code != exitRefused || strings.Contains(line, "holds gitleaks.toml") || !strings.Contains(line, "not found") {
		t.Errorf("without the switch: %d, %q; want the run stopped past the path, at the missing gitleaks", code, line)
	}
	r.rules = true
	if code, line := r.scan(spans, "none-here"); code != exitRefused || strings.Contains(line, "gitleaks.toml") {
		t.Errorf("under the switch: %d, %q; want the run stopped past the path, at the missing gitleaks", code, line)
	}
}

// Under the switch the pushed rules file is held to the check a base file is held to, because once it lands it is the
// base file: one that fails it is refused with the reason, and one that passes goes on past the path.
//
// What it costs when this fails: a push lands a rules file that every later push refuses, the push that rewords it
// included, and only a commit made on GitHub mends it.
func TestAPushedRulesFileThatTheBaseCheckWouldRefuseIsRefusedUnderTheSwitch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, text string
		refused    bool
	}{
		{"a comment on a key line", "[extend]\nuseDefault = true # keep the defaults\n", true},
		{"the word in a description", "[extend]\nuseDefault = true\n\n[[rules]]\ndescription = 'extend the defaults'\n", true},
		{"a table of its own beside it", "[extend]\nuseDefault = true\ndisabledRules = ['generic-api-key']\n", true},
		{"the plain table", "[extend]\nuseDefault = true\n# keep the defaults\n", false},
	} {
		dir := repoWithConfig(t, "[extend]\nuseDefault = true\n", c.text)
		spans := []span{{base: git(t, dir, "rev-parse", "HEAD~1"), head: git(t, dir, "rev-parse", "HEAD")}}
		r := configRunner(t, dir)
		r.rules = true
		code, line := r.scan(spans, "none-here")
		if c.refused && (code != exitRefused || !strings.Contains(line, "the pushed .gitleaks.toml is refused")) {
			t.Errorf("%s: %d, %q; want refused with the reason", c.name, code, line)
		}
		if !c.refused && strings.Contains(line, "the pushed .gitleaks.toml is refused") {
			t.Errorf("%s: %d, %q; want it past the check", c.name, code, line)
		}
	}
}

// Under the switch a base ref with no rules file gives the defaults by name, so a pushed file is not taken from the
// work tree; without it there is no config, as before.
//
// What it costs when this fails: the first rules file scans its own push.
func TestUnderTheSwitchABaseWithNoRulesScansWithTheDefaults(t *testing.T) {
	t.Parallel()
	dir := repoWithConfig(t, "useDefault = true\n", "useDefault = true\n# changed\n")
	r := configRunner(t, dir)
	r.baseRef = "refs/remotes/origin/none"
	if p, err := r.scanConfig(t.TempDir()); p != "" || err != nil {
		t.Errorf("without the switch: %q, %v; want no config", p, err)
	}
	r.rules = true
	p, err := r.scanConfig(t.TempDir())
	if err != nil || p == "" {
		t.Fatalf("under the switch: %q, %v; want a config", p, err)
	}
	if text, _ := os.ReadFile(p); string(text) != "[extend]\nuseDefault = true\n" {
		t.Errorf("the config is %q", text)
	}
}
