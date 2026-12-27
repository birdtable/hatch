package secrets

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Where the rules are another file of the tree than the root .gitleaks.toml, a change of the root one is red in a
// range and a staged change. With the root one among the configs, with configs outside the tree alone, and for a
// deletion, it stays green.
//
// What it costs when this fails: a change lands a root rules file that the scan's rules never held to anything, or a
// repository cannot change or remove its own.
func TestARootRulesFileBesideOtherRulesOfTheTreeMayNotChange(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	const want = `".gitleaks.toml" is changed in what is scanned`
	const other = "gate/rules.toml"
	outside := filepath.Join(t.TempDir(), "rules.toml")
	write(t, filepath.Dir(outside), filepath.Base(outside), baseRules)
	setup := func() string { return repo(t, map[string]string{".gitleaks.toml": baseRules, other: baseRules}) }

	dir := setup()
	stage(t, dir, map[string]string{".gitleaks.toml": baseRules + "# a comment\n"})
	if code, got := scanWith(t, bin, dir, []string{other}, "--staged"); code != 1 || !strings.Contains(got, want) || !strings.Contains(got, other) {
		t.Errorf("staged: exit %d, want 1 for %s:\n%s", code, want, got)
	}
	gitT(t, dir, "commit", "-q", "-m", "root rules")
	rng := []string{"--range", "HEAD~1..HEAD"}
	if code, got := scanWith(t, bin, dir, []string{other}, rng...); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a range: exit %d, want 1 for %s:\n%s", code, want, got)
	}
	// The switch for a rules change opens nothing here: it is for the file the scan's rules come from.
	var b bytes.Buffer
	allowed := append([]string{"--gitleaks", bin, "--dir", dir, "--config", filepath.Join(dir, filepath.FromSlash(other))}, rng...)
	if code := RunAllowingRules(context.Background(), allowed, &b, &b); code != 1 || !strings.Contains(b.String(), want) {
		t.Errorf("a range under the switch: exit %d, want 1 for %s:\n%s", code, want, &b)
	}
	b.Reset()
	copied := append([]string{"--gitleaks", bin, "--dir", dir, "--config", outside}, rng...)
	if code := RunCopy(context.Background(), copied, other, true, &b, &b); code != 1 || !strings.Contains(b.String(), want) {
		t.Errorf("a copy that stands for %s, under the switch: exit %d, want 1 for %s:\n%s", other, code, want, &b)
	}
	if code, got := scanWith(t, bin, dir, []string{".gitleaks.toml", other}, rng...); code != 0 {
		t.Errorf("with the root file among the configs: exit %d, want 0:\n%s", code, got)
	}
	code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir, "--config", outside}, rng...)...)
	if code != 0 {
		t.Errorf("with a config outside the tree alone: exit %d, want 0:\n%s%s", code, out, errb)
	}
	// hatch leak's --secrets-config: the copy is outside the tree and stands for a file of it.
	var o, e bytes.Buffer
	args := append([]string{"--gitleaks", bin, "--dir", dir, "--config", outside}, rng...)
	if code := RunCopy(context.Background(), args, other, false, &o, &e); code != 1 || !strings.Contains(e.String(), want) {
		t.Errorf("a copy that stands for %s: exit %d, want 1 for %s:\n%s%s", other, code, want, &o, &e)
	}

	dir = setup()
	gitT(t, dir, "rm", "-q", ".gitleaks.toml")
	commit(t, dir, "drop the root rules", nil)
	if code, got := scanWith(t, bin, dir, []string{other}, rng...); code != 0 {
		t.Errorf("a deletion: exit %d, want 0:\n%s", code, got)
	}
}
