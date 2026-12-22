package secrets

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// longRules is a rules file of about 250,000 bytes, all comments after the base's rules and no blank line among
// them, with text at byte at, and the number of the line that holds it.
func longRules(at int, text string) (string, int) {
	const line = "# some plain words here\n"
	head := baseRules + strings.Repeat(line, (at-len(baseRules)-2)/len(line))
	body := head + "#" + strings.Repeat(" ", at-len(head)-1) + text + "\n" + strings.Repeat(line, (250_000-at)/len(line))
	return body, strings.Count(body[:at], "\n") + 1
}

// rulesRepo is a repository whose rules file is base, and a scan of the commit that changes it to pushed.
func rulesRepo(t *testing.T, bin, base, pushed string) (int, string) {
	t.Helper()
	dir := repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": base})
	config := filepath.Join(t.TempDir(), "gitleaks.toml")
	if err := os.WriteFile(config, []byte(baseRules), 0o600); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "a change", map[string]string{".gitleaks.toml": pushed})
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", config, "--range", "HEAD~1..HEAD")
	return code, out + errb
}

// A token on an added line, across a cut gitleaks makes in a long rules file, is found and placed at its line of the
// whole file. So is one in a line longer than a piece.
//
// What it costs when this fails: a push publishes a token written into a long rules file.
func TestASecretAcrossACutOfALongRulesFileIsFound(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	secret := tokenForTest(t)
	giant := func(at int) (string, int) {
		body := baseRules + "#" + strings.Repeat(" word", 50_000) + "\n"
		return body[:at] + secret + body[at+len(secret):], strings.Count(baseRules, "\n") + 1
	}
	for name, c := range map[string]struct {
		at   int
		made func(int) (string, int)
	}{
		"the first cut":           {firstCut, func(at int) (string, int) { return longRules(at, secret) }},
		"a later cut":             {laterCut, func(at int) (string, int) { return longRules(at, secret) }},
		"a line longer than that": {firstCut, giant},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body, line := c.made(c.at - len(secret)/2)
			if !missedBy(t, bin, []byte(body)) {
				t.Error("gitleaks finds the token in the whole file, so it does not cut there")
			}
			code, all := rulesRepo(t, bin, baseRules, body)
			want := "rule github-pat at " + rulesFile + ":" + strconv.Itoa(line)
			if code != 1 || strings.Count(all, want) != 1 || strings.Contains(all, secret) {
				t.Errorf("exit %d, want 1 with %q once and no token:\n%s", code, want, all)
			}
		})
	}
}

// In a long rules file too, only what a push adds is refused: a token on a line the base already holds stays
// unreported, at a cut as anywhere. One finding that the whole file and a piece both show is said once.
//
// What it costs when this fails: a long rules file that names a token can never change, or one secret reads as two.
func TestOnlyAddedLinesOfALongRulesFileAreRefused(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	for name, at := range map[string]int{"at the first cut": firstCut - 20, "away from a cut": 10_000} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body, line := longRules(at, tokenForTest(t))
			if code, got := rulesRepo(t, bin, body, "# a note\n"+body); code != 0 {
				t.Errorf("a line added above a token the base holds: exit %d, want 0:\n%s", code, got)
			}
			code, got := rulesRepo(t, bin, baseRules, body)
			if code != 1 || strings.Count(got, rulesFile+":"+strconv.Itoa(line)) != 1 {
				t.Errorf("the token added: exit %d, want 1 naming line %d once:\n%s", code, line, got)
			}
		})
	}
}
