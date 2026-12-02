package leak

import (
	"os"
	"strings"
	"testing"
)

// The secrets step hands the rules file to hatch secrets as refused unless the switch is set, and under it as
// allowed: with no gitleaks at all, the first stops at the path and the second goes past it.
//
// What it costs when this fails: the switch does nothing, or the file passes with nobody having said so.
func TestTheSecretsStepLetsTheRulesFileByOnlyUnderTheSwitch(t *testing.T) {
	dir := repoWithConfig(t, "useDefault = true\n", "useDefault = true\n# changed\n")
	spans := []span{{base: git(t, dir, "rev-parse", "HEAD~1"), head: git(t, dir, "rev-parse", "HEAD")}}
	r := configRunner(t, dir)
	if code, line := r.scan(spans, "none-here"); code != exitRefused || !strings.Contains(line, "holds gitleaks.toml") {
		t.Errorf("without the switch: %d, %q; want refused for the path", code, line)
	}
	r.rules = true
	if code, line := r.scan(spans, "none-here"); code != exitRefused || strings.Contains(line, "gitleaks.toml") {
		t.Errorf("under the switch: %d, %q; want the run stopped past the path, at the missing gitleaks", code, line)
	}
}

// Under the switch a base ref with no rules file gives the defaults by name, so a pushed file is not taken from the
// work tree; without it there is no config, as before.
//
// What it costs when this fails: the first rules file scans its own push.
func TestUnderTheSwitchABaseWithNoRulesScansWithTheDefaults(t *testing.T) {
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
