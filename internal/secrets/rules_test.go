package secrets

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A change of the root .gitleaks.toml is red without the switch and passes with it, and the pass is scanned by the
// config the caller names: a secret the pushed rules would allow is still found.
//
// What it costs when this fails: a push brings the rule that lets its own secret through, or no repository can
// bring in a rules file at all.
func TestTheRulesFilePassesOnlyUnderTheSwitchAndScansNothing(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	base := filepath.Join(t.TempDir(), "base.toml")
	if err := os.WriteFile(base, []byte("[extend]\nuseDefault = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowAll := "[extend]\nuseDefault = true\n\n[[allowlists]]\npaths = ['''.*''']\n"
	scan := func(dir string, run func(context.Context, []string, *bytes.Buffer) int) (int, string) {
		var out bytes.Buffer
		code := run(context.Background(), []string{"--range", "HEAD~1..HEAD", "--gitleaks", bin, "--dir", dir, "--config", base}, &out)
		return code, out.String()
	}
	plain := func(ctx context.Context, args []string, b *bytes.Buffer) int { return Run(ctx, args, b, b) }
	allowing := func(ctx context.Context, args []string, b *bytes.Buffer) int {
		return RunAllowingRules(ctx, args, b, b)
	}

	clean := repo(t, map[string]string{"a.txt": "nothing here\n"})
	commit(t, clean, "rules", map[string]string{".gitleaks.toml": allowAll})
	if code, got := scan(clean, plain); code != 1 || !strings.Contains(got, "holds gitleaks.toml") {
		t.Errorf("a rules change without the switch: exit %d, want 1 for its path:\n%s", code, got)
	}
	if code, got := scan(clean, allowing); code != 0 {
		t.Errorf("a rules change under the switch: exit %d, want 0:\n%s", code, got)
	}

	leaky := repo(t, map[string]string{"a.txt": "nothing here\n"})
	commit(t, leaky, "rules and a token", map[string]string{".gitleaks.toml": allowAll, "b.txt": "token = " + tokenForTest(t) + "\n"})
	if code, got := scan(leaky, allowing); code != 1 || !strings.Contains(got, "it found a secret") {
		t.Errorf("a secret the pushed rules allow: exit %d, want 1 for the finding:\n%s", code, got)
	}
}

// The switch passes one path, added or changed as a regular file. A deletion, another path that holds
// gitleaks.toml, and a .gitleaksignore stay red.
//
// What it costs when this fails: the switch for a rules change also passes a file nobody was asked to read.
func TestTheSwitchPassesOnlyTheRootRulesFile(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		files  map[string]string
		remove string
		want   string
	}{
		"deleted":          {remove: ".gitleaks.toml", want: "is deleted, or left as no regular file"},
		"in a folder":      {files: map[string]string{"sub/.gitleaks.toml": "x\n"}, want: "holds gitleaks.toml"},
		"another name":     {files: map[string]string{"my-gitleaks.toml": "x\n"}, want: "holds gitleaks.toml"},
		"beside an ignore": {files: map[string]string{".gitleaks.toml": "y\n", ".gitleaksignore": "x\n"}, want: ".gitleaksignore"},
	} {
		dir := repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": "x\n"})
		if c.remove != "" {
			gitT(t, dir, "rm", "-q", c.remove)
		}
		commit(t, dir, name, c.files)
		// A .gitleaksignore is refused in the root before any commit is read: take it off the disk, so the row
		// reads the commit.
		if _, ok := c.files[".gitleaksignore"]; ok {
			if err := os.Remove(filepath.Join(dir, ".gitleaksignore")); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		code := RunAllowingRules(context.Background(), []string{"--range", "HEAD~1..HEAD", "--gitleaks", "none-here", "--dir", dir, "--config", "none.toml"}, &out, &out)
		if code != 1 || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: exit %d, want 1 naming %q:\n%s", name, code, c.want, out.String())
		}
	}
}
