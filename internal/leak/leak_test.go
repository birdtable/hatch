package leak

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// push makes a repository with a base commit and a second commit that writes files, and returns the folder and the
// variable value a hook would give: the second commit over the first.
func push(t *testing.T, files map[string]string, message string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "README")
	git(t, dir, "commit", "-q", "-m", "base")
	base := git(t, dir, "rev-parse", "HEAD")
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
	}
	git(t, dir, "commit", "-q", "-m", message)
	return dir, git(t, dir, "rev-parse", "HEAD") + ":" + base
}

func leak(t *testing.T, dir string, env ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	environ := append(os.Environ(), "NAMES_FILE="+filepath.Join(t.TempDir(), "none"))
	code := Run(context.Background(), dir, append(environ, env...), []string{"--names-list-env", "NAMES_FILE"}, &out, &errb)
	return code, out.String(), errb.String()
}

// A change under hooks/ is refused and named, and HATCH_ALLOW_HOOKS=1 lets the run on, naming the files it allowed.
//
// What it costs when this fails: a push changes what runs on every clone's next push with nobody having said so.
func TestAChangeUnderHooksIsRefusedUnlessAllowed(t *testing.T) {
	dir, refs := push(t, map[string]string{"hooks/pre-push": "#!/bin/sh\n"}, "change a hook")
	code, out, errb := leak(t, dir, RefsVar+"="+refs)
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") || !strings.Contains(out, "hooks refused") {
		t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
	}
	code, out, errb = leak(t, dir, RefsVar+"="+refs, AllowHooksVar+"=1")
	if !strings.Contains(out, "hooks ok, "+AllowHooksVar+"=1 allowed hooks/pre-push") || !strings.Contains(out, "public-text ok") {
		t.Errorf("allowed? exit %d\nout %s\nerr %s", code, out, errb)
	}
	if code != 2 || !strings.Contains(errb, "names") {
		t.Errorf("a list that cannot be read is exit 2 at the names step, got %d\n%s", code, errb)
	}
}

// A line, a path and a commit message the patterns refuse are exit 1 with their place and class, and the text itself
// is never printed.
//
// What it costs when this fails: the push publishes what the pull request's public-text check would have refused,
// or the refusal prints the secret it found.
func TestPublicTextIsRefusedByPlaceAndNeverPrinted(t *testing.T) {
	word := "PD" + "-225"
	dir, refs := push(t, map[string]string{"notes.txt": "fine\nsee " + word + "\n", word + ".md": "x\n"}, "mention "+word)
	code, out, errb := leak(t, dir, RefsVar+"="+refs)
	if code != 1 || !strings.Contains(out, "public-text refused") {
		t.Fatalf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, word) {
		t.Errorf("the refusal printed the text it found:\n%s%s", out, errb)
	}
	for _, want := range []string{"notes.txt, line 2: a decision id", "the path of file", "message line 1: a decision id"} {
		if !strings.Contains(errb, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, errb)
		}
	}
}

// A run that cannot read what leaves refuses: no refs, a ref that is not HEAD, a remote commit the clone lacks.
//
// What it costs when this fails: a push whose range is unknown passes as clean.
func TestARunThatCannotReadTheRangeIsExit2(t *testing.T) {
	dir, refs := push(t, map[string]string{"a.txt": "a\n"}, "add a")
	head, remote, _ := strings.Cut(refs, ":")
	for name, env := range map[string]string{
		"no variable":     "",
		"not an entry":    RefsVar + "=nonsense",
		"not the HEAD":    RefsVar + "=" + remote + ":" + remote,
		"remote not here": RefsVar + "=" + head + ":" + strings.Repeat("a", 40),
	} {
		var extra []string
		if env != "" {
			extra = []string{env}
		}
		code, out, errb := leak(t, dir, extra...)
		if code != 2 || strings.Contains(out, " ok") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}
