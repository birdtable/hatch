package secrets

import (
	"path/filepath"
	"strings"
	"testing"
)

// The tree a scope ends at is read whole: a path holding gitleaks.toml, or a .gitleaksignore, that the base
// holds and no commit of the scope changes is refused by name in a range, a staged change and a ref. The
// refusal comes before gitleaks is looked for, so these rows need none.
//
// What it costs when this fails: a file gitleaks skips unread, or one that drops findings, stays in the tree
// of a green scan.
func TestARefusedPathTheTreeHoldsIsRedThoughUnchanged(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]struct{ named, advice string }{
		"gate/gitleaks.toml":    {`"gate/gitleaks.toml" holds gitleaks.toml`, "rename it"},
		"a/my-gitleaks.toml.md": {`"a/my-gitleaks.toml.md" holds gitleaks.toml`, "rename it"},
		"sub/.gitleaksignore":   {`"sub/.gitleaksignore" is a .gitleaksignore`, "rename it or delete it"},
	} {
		dir := repo(t, map[string]string{"a.txt": "nothing here\n", path: "x\n"})
		commit(t, dir, "another file", map[string]string{"b.txt": "nothing here\n"})
		refused := func(mode string, args ...string) {
			t.Helper()
			code, out, errb := runSecrets(t, append([]string{"--gitleaks", "none-here", "--dir", dir}, args...)...)
			if got := out + errb; code != 1 || !strings.Contains(got, want.named) || !strings.Contains(got, want.advice) {
				t.Errorf("%s, %s: exit %d, want 1 for %s:\n%s", path, mode, code, want.named, got)
			}
		}
		refused("a range", "--range", "HEAD~1..HEAD")
		refused("a ref", "--ref", "HEAD")
		refused("a tree", "--tree")
		write(t, dir, "b.txt", "still nothing here\n")
		gitT(t, dir, "add", "b.txt")
		refused("a staged change", "--staged")
	}
}

// The same tree is green once the change renames or deletes the path, and with the two files that pass: the
// root .gitleaks.toml left alone beside a --config outside the tree, and a root file a --config names.
//
// What it costs when this fails: a repository cannot push the change that mends it, or one that holds its
// rules in the root cannot push at all.
func TestARenameOrARootRulesFileStaysGreen(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	const rules = "[extend]\nuseDefault = true\n"
	outside := filepath.Join(t.TempDir(), "rules.toml")
	write(t, filepath.Dir(outside), filepath.Base(outside), rules)
	green := func(what, dir string, args ...string) {
		t.Helper()
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 0 {
			t.Errorf("%s: exit %d, want 0:\n%s%s", what, code, out, errb)
		}
	}
	for held, moved := range map[string]string{"gate/gitleaks.toml": "gate/rules.toml", "sub/.gitleaksignore": "sub/ignored.txt"} {
		for what, args := range map[string][]string{"renamed": {"mv", held, moved}, "deleted": {"rm", "-q", held}} {
			dir := repo(t, map[string]string{held: rules, "a.txt": "nothing here\n", filepath.Dir(held) + "/b.txt": "nothing here\n"})
			gitT(t, dir, args...)
			green(held+" "+what+", staged", dir, "--staged")
			commit(t, dir, what, nil)
			green(held+" "+what+", in a range", dir, "--range", "HEAD~1..HEAD")
		}
	}
	dir := repo(t, map[string]string{".gitleaks.toml": rules, "a.txt": "nothing here\n"})
	commit(t, dir, "another file", map[string]string{"b.txt": "nothing here\n"})
	green("the root .gitleaks.toml", dir, "--range", "HEAD~1..HEAD", "--config", outside)
	dir = repo(t, map[string]string{"my-gitleaks.toml": rules, "a.txt": "nothing here\n"})
	commit(t, dir, "another file", map[string]string{"b.txt": "nothing here\n"})
	green("a root file a --config names", dir, "--range", "HEAD~1..HEAD", "--config", filepath.Join(dir, "my-gitleaks.toml"))
}
