package secrets

import (
	"strings"
	"testing"
)

// A path holding gitleaks.toml is refused only where a commit of what is scanned leaves it in its tree: an
// addition or a change, in any commit of the range. A deletion passes, and so does the old side of a rename,
// which git's --no-renames lists as a deletion. A file added in one commit and renamed away in a later one is
// still refused: gitleaks skipped it unread in the commit that added it.
//
// What it costs when this fails: a range that only moves or removes a gitleaks.toml is red, and a repository
// cannot retire the file; or a range that adds one and moves it on in the next commit passes unread.
func TestAPathHoldingGitleaksTomlIsRefusedOnlyWhereACommitLeavesIt(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	const holds = `"x/gitleaks.toml" holds gitleaks.toml`
	scan := func(dir string, args ...string) (int, string) {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		return code, out + errb
	}
	held := func() string {
		return repo(t, map[string]string{"x/gitleaks.toml": "one\ntwo\n", "a.txt": "nothing here\n"})
	}
	rename := func(dir string) { gitT(t, dir, "mv", "x/gitleaks.toml", "x/rules.toml") }
	remove := func(dir string) { gitT(t, dir, "rm", "-q", "x/gitleaks.toml") }

	// 1 and 2: the base holds the file, and the range renames it away or deletes it.
	for name, change := range map[string]func(string){"1: renamed away": rename, "2: deleted": remove} {
		dir := held()
		change(dir)
		commit(t, dir, name, nil)
		if code, got := scan(dir, "--range", "HEAD~1..HEAD"); code != 0 {
			t.Errorf("%s, in a range: exit %d, want 0:\n%s", name, code, got)
		}
	}

	// 3: added in one commit, then renamed away or deleted in a later one.
	for name, change := range map[string]func(string){"renamed away": rename, "deleted": remove} {
		dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
		commit(t, dir, "add", map[string]string{"x/gitleaks.toml": "one\ntwo\n"})
		change(dir)
		commit(t, dir, name, nil)
		if code, got := scan(dir, "--range", "HEAD~2..HEAD"); code != 1 || !strings.Contains(got, holds) {
			t.Errorf("3: added, then %s: exit %d, want 1 for %s:\n%s", name, code, holds, got)
		}
	}

	// 4: the same under --staged, where they apply.
	for name, change := range map[string]func(string){"renamed away": rename, "deleted": remove} {
		dir := held()
		change(dir)
		if code, got := scan(dir, "--staged"); code != 0 {
			t.Errorf("4: staged, %s: exit %d, want 0:\n%s", name, code, got)
		}
	}
	dir := held()
	write(t, dir, "x/gitleaks.toml", "one\ntwo\nthree\n")
	gitT(t, dir, "add", "x/gitleaks.toml")
	if code, got := scan(dir, "--staged"); code != 1 || !strings.Contains(got, holds) {
		t.Errorf("4: staged change: exit %d, want 1 for %s:\n%s", code, holds, got)
	}
}

// A secret in a file renamed away from gitleaks.toml is found under its new name. Git pairs a rename with
// its old path by default and prints a pure rename with no hunk, so gitleaks read nothing of the file, under
// either name; the scan and its count are made with --no-renames, and the file is read whole.
//
// What it costs when this fails: a file whose content was never read (it held gitleaks.toml, which gitleaks
// skips) is renamed in a range that is green, and a token in it is in the repository unread.
func TestASecretInAFileRenamedAwayFromGitleaksTomlIsFound(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := tokenForTest(t)
	build := func() string {
		dir := repo(t, map[string]string{"x/gitleaks.toml": "token = " + secret + "\n", "a.txt": "nothing here\n"})
		gitT(t, dir, "mv", "x/gitleaks.toml", "x/rules.toml")
		return dir
	}
	dir := build()
	commit(t, dir, "rename", nil)
	for mode, c := range map[string]struct {
		dir  string
		args []string
	}{
		"a range": {dir, []string{"--range", "HEAD~1..HEAD"}},
		"staged":  {build(), []string{"--staged"}},
	} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", c.dir}, c.args...)...)
		if got := out + errb; code != 1 || !strings.Contains(got, "it found a secret") || strings.Contains(got, secret) {
			t.Errorf("%s: exit %d, want 1 for a finding, the token not in the output:\n%s", mode, code, got)
		}
	}
}
