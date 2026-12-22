package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const marker = "FORBIDDEN-123456" // what baseRules' own rule finds

// stage writes files in dir and stages them.
func stage(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		gitT(t, dir, "add", "--", name)
	}
}

// scanWith runs hatch secrets in dir with each of configs, paths below dir.
func scanWith(t *testing.T, bin, dir string, configs []string, mode ...string) (int, string) {
	t.Helper()
	args := []string{"--gitleaks", bin, "--dir", dir}
	for _, c := range configs {
		args = append(args, "--config", filepath.Join(dir, filepath.FromSlash(c)))
	}
	code, out, errb := runSecrets(t, append(args, mode...)...)
	return code, out + errb
}

// A staged change with no commit under it, in a new repository or on an orphan branch, has no base, so it is red
// with a config of the work tree and is never scanned by the staged rules.
//
// What it costs when this fails: the first commit brings the rules that pass its own secret.
func TestAStagedChangeWithNoBaseIsNotScannedByItsOwnRules(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	fresh := repo(t)
	orphan := repo(t, map[string]string{".gitleaks.toml": baseRules})
	gitT(t, orphan, "checkout", "-q", "--orphan", "other")
	for name, dir := range map[string]string{"a new repository": fresh, "an orphan branch": orphan} {
		stage(t, dir, map[string]string{".gitleaks.toml": allowAllTo, "b.txt": "word = " + marker + "\n"})
		if code, got := scanWith(t, bin, dir, []string{".gitleaks.toml"}, "--staged"); code != 1 || !strings.Contains(got, "has no base") {
			t.Errorf("%s: exit %d, want 1 for the missing base:\n%s", name, code, got)
		}
	}
}

// The changed text of every config of the work tree is scanned by the base's rules, one that gitleaks's default
// allow-list skips by its name among them.
//
// What it costs when this fails: a secret written in a rules file is read by nobody.
func TestTheTextOfAChangedConfigOfTheTreeIsScanned(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	for _, config := range []string{"team-gitleaks.toml", "gate/rules.toml"} {
		dir := repo(t, map[string]string{config: baseRules})
		commit(t, dir, "a line", map[string]string{config: baseRules + "# " + marker + "\n"})
		if code, got := scanWith(t, bin, dir, []string{config}, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(got, "found a secret") {
			t.Errorf("a marker inside %s: exit %d, want 1 for the finding:\n%s", config, code, got)
		}
	}
}

// Every config of the work tree is held to what the root .gitleaks.toml is held to: a change may not give it an
// [extend] path, or leave it as a link.
//
// What it costs when this fails: a change lands a rules file that every later scan refuses or reads elsewhere.
func TestAConfigOfTheTreeKeepsItsExtendAndRegularFileChecks(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	const config = "gate/rules.toml"

	dir := repo(t, map[string]string{config: baseRules})
	commit(t, dir, "an extend", map[string]string{config: "[extend]\npath = \"other.toml\"\n"})
	if code, got := scanWith(t, bin, dir, []string{config}, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(got, "would loosen") {
		t.Errorf("an [extend] path: exit %d, want 1 by name:\n%s", code, got)
	}

	// The link is in a commit that is not checked out, so the file on disk is the regular one.
	dir = repo(t, map[string]string{config: baseRules})
	gitT(t, dir, "checkout", "-q", "-b", "topic")
	p := filepath.Join(dir, filepath.FromSlash(config))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.toml", p); err != nil {
		t.Skipf("no links here: %v", err) //nolint:forbidigo // a file system that holds no symlink cannot be asked for a link
	}
	gitT(t, dir, "commit", "-q", "-a", "-m", "a link")
	gitT(t, dir, "checkout", "-q", "main")
	if code, got := scanWith(t, bin, dir, []string{config}, "--range", "main..topic"); code != 1 || !strings.Contains(got, "no regular file") {
		t.Errorf("a config left as a link: exit %d, want 1 by name:\n%s", code, got)
	}
}

// A reviewed edit of the rules alone is green and says that the rules changed, staged and as a range, and so does a
// deletion that leaves the file on disk.
//
// What it costs when this fails: looser rules pass with nothing to tell the reviewer to read them.
func TestAChangeOfTheRulesIsNamedOnAGreenRun(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	for _, config := range []string{".gitleaks.toml", "gate/rules.toml"} {
		for name, change := range map[string]func(dir string){
			"an edit":    func(dir string) { stage(t, dir, map[string]string{config: baseRules + "# a comment\n"}) },
			"a deletion": func(dir string) { gitT(t, dir, "rm", "-q", "--cached", "--", config) },
		} {
			dir := repo(t, map[string]string{config: baseRules})
			change(dir)
			line := `hatch secrets: rules changed: "` + config + `"`
			if code, got := scanWith(t, bin, dir, []string{config}, "--staged"); code != 0 || !strings.Contains(got, line) {
				t.Errorf("%s of %s, staged: exit %d, want 0 and %q:\n%s", name, config, code, line, got)
			}
			gitT(t, dir, "commit", "-q", "-m", name)
			if code, got := scanWith(t, bin, dir, []string{config}, "--range", "HEAD~1..HEAD"); code != 0 || !strings.Contains(got, line) {
				t.Errorf("%s of %s, as a range: exit %d, want 0 and %q:\n%s", name, config, code, line, got)
			}
		}
	}
}

// Looser rules do not scan the change that brings them, in one commit or put back by a later one, and a config the
// change adds is red beside one the base holds.
//
// What it costs when this fails: a change passes its own secret.
func TestLooserRulesDoNotScanTheChangeThatBringsThem(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	rules := []string{".gitleaks.toml"}
	red := func(what, dir string, configs []string, want string, mode ...string) {
		t.Helper()
		if code, got := scanWith(t, bin, dir, configs, mode...); code != 1 || !strings.Contains(got, want) {
			t.Errorf("%s: exit %d, want 1 and %q:\n%s", what, code, want, got)
		}
	}

	dir := repo(t, map[string]string{".gitleaks.toml": baseRules})
	stage(t, dir, map[string]string{".gitleaks.toml": allowAllTo, "b.txt": "word = " + marker + "\n"})
	red("staged", dir, rules, "found a secret", "--staged")
	gitT(t, dir, "commit", "-q", "-m", "loose")
	red("as a range", dir, rules, "found a secret", "--range", "HEAD~1..HEAD")
	commit(t, dir, "put back", map[string]string{".gitleaks.toml": baseRules})
	red("put back by a later commit", dir, rules, "found a secret", "--range", "HEAD~2..HEAD")

	dir = repo(t, map[string]string{".gitleaks.toml": baseRules})
	commit(t, dir, "a second config", map[string]string{"gate/rules.toml": allowAllTo})
	red("a config the change adds", dir, []string{".gitleaks.toml", "gate/rules.toml"}, "holds no regular file", "--range", "HEAD~1..HEAD")
}
