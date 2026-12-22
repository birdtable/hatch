package leak

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gittest"
)

// secretsConfigRepo is a repository whose base (origin/main) holds the files of base and whose pushed commit then
// writes those of pushed, and the span of that push.
func secretsConfigRepo(t *testing.T, base, pushed map[string]*string) (string, []span) {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	apply := func(files map[string]*string, message string) string {
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(*body), 0o600); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", "--", name)
		}
		git(t, dir, "commit", "-q", "-m", message)
		return git(t, dir, "rev-parse", "HEAD")
	}
	b := apply(base, "base")
	git(t, dir, "update-ref", "refs/remotes/origin/main", b)
	h := apply(pushed, "push")
	return dir, []span{{base: b, head: h}}
}

func namedRunner(t *testing.T, dir, config string) *runner {
	t.Helper()
	return &runner{ctx: context.Background(), git: openGit(t), top: dir, baseRef: "refs/remotes/origin/main", timeout: time.Minute, secretsConfig: config,
		stdout: &strings.Builder{}, stderr: &strings.Builder{}}
}

// --secrets-config names a file of the tree and the scan is given its path, to read from the base; a path that is
// absolute, climbs, or is not clean is no value, and a first push is not changed by it.
//
// What it costs when this fails: a repository's own rules file is not the scan's rules, or a path outside the tree is.
func TestTheSecretsConfigIsTheNamedFileOfTheTree(t *testing.T) {
	t.Parallel()
	dir, _ := secretsConfigRepo(t, map[string]*string{"gate/leaks.toml": new("[extend]\nuseDefault = true\n")}, map[string]*string{"a.txt": new("a\n")})
	got, err := namedRunner(t, dir, "gate/leaks.toml").scanConfig(t.TempDir())
	if want := "named-secrets.toml"; err != nil || filepath.Base(got) != want {
		t.Errorf("the config is %q, %v; want a file named %q", got, err, want)
	}
	first := namedRunner(t, dir, "gate/leaks.toml")
	first.first = true
	if got, err := first.scanConfig(t.TempDir()); err != nil || filepath.Base(got) != "gitleaks.toml" {
		t.Errorf("a first push is read by its own rules, got %q, %v", got, err)
	}
	for _, bad := range []string{"gitleaks.toml", "gate/Gitleaks.TOML", "a/my-gitleaks.toml", ".gitleaks.toml", "/etc/x.toml", "../x.toml", "a/../x.toml", "./x.toml", "a//x.toml", "a\\x.toml", ".", ".."} {
		if secretsConfigProblem(bad) == "" {
			t.Errorf("%q is taken as a path of the tree", bad)
		}
	}
	for _, ok := range []string{"", "gate/leaks-plugins.toml", "x.toml"} {
		if why := secretsConfigProblem(ok); why != "" {
			t.Errorf("%q is refused: %s", ok, why)
		}
	}
}

// A named file that the base holds none of, one that is a link or under one, and one whose base copy extends a path
// are each an error before gitleaks runs (exit 2, as for the root file of a base that cannot be read), as for hatch secrets --config.
//
// What it costs when this fails: a push brings the rules of its own scan, or the scan reads another file.
func TestANamedSecretsConfigThatIsALinkMissingOrExtendingIsRefused(t *testing.T) {
	t.Parallel()
	good := "[extend]\nuseDefault = true\n"
	for name, c := range map[string]struct {
		base, pushed map[string]*string
		link, target string
		want         string
	}{
		"not at the base":     {base: map[string]*string{"a.txt": new("a\n")}, pushed: map[string]*string{"gate/leaks.toml": new(good)}, want: "holds no regular file there"},
		"extends a path":      {base: map[string]*string{"gate/leaks.toml": new("[extend]\npath = \"other.toml\"\n")}, pushed: map[string]*string{"a.txt": new("a\n")}, want: "is refused"},
		"a link in the tree":  {base: map[string]*string{"gate/leaks.toml": new(good), "real.toml": new(good)}, pushed: map[string]*string{"a.txt": new("a\n")}, link: "gate/leaks.toml", target: "../real.toml", want: "is, or is under, a link"},
		"a folder that links": {base: map[string]*string{"gate/leaks.toml": new(good), "elsewhere/leaks.toml": new(good)}, pushed: map[string]*string{"a.txt": new("a\n")}, link: "gate", target: "elsewhere", want: "is, or is under, a link"},
	} {
		dir, spans := secretsConfigRepo(t, c.base, c.pushed)
		if c.link != "" {
			if err := os.RemoveAll(filepath.Join(dir, c.link)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.target, filepath.Join(dir, c.link)); err != nil {
				t.Skipf("no links here: %v", err) //nolint:forbidigo // a file system that holds no symlink cannot be asked for a link
			}
		}
		code, msg := namedRunner(t, dir, "gate/leaks.toml").scan(spans, filepath.Join(t.TempDir(), "gitleaks"))
		if code != exitError || !strings.Contains(msg, c.want) {
			t.Errorf("%s: exit %d, reason %q; want red naming %q", name, code, msg, c.want)
		}
	}
}

// With --secrets-config the push is scanned by the named file as the base holds it: a finding its allow-list covers
// passes (and is refused without the flag), and a push that widens that allow-list in the same push is still scanned
// by the base's. Run with the real gitleaks.
//
// What it costs when this fails: a repository whose rules are not at the root cannot pass its own push check, or a
// push loosens the rules that scan it.
func TestTheSecretsConfigAppliesTheNamedRulesFromTheBase(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the real gitleaks") //nolint:forbidigo // as the first-push tests: short runs do not build gitleaks, CI proves it
	}
	t.Parallel()
	key := "api_key = \"" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU" + "\"\n"
	rules := func(paths string) *string {
		return new("[extend]\nuseDefault = true\n\n[[allowlists]]\npaths = ['''" + paths + "''']\n")
	}
	base := map[string]*string{"go.mod": new("module example.com/root\n\ngo 1.21\n"), "gate/leaks.toml": rules("docs/.*")}
	for _, name := range []string{"tools/gitleaks.mod", "tools/gitleaks.sum"} {
		pin, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		base[name] = new(string(pin))
	}
	// run pushes the last of pushes on a branch, the earlier ones having been pushed before it: its range starts at the
	// branch tip they leave, as for a branch already on the remote, while origin/main stays at base.
	run := func(pushes []map[string]*string, args ...string) (int, string, string) {
		dir, spans := secretsConfigRepo(t, base, pushes[0])
		for _, files := range pushes[1:] {
			for name, body := range files {
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(*body), 0o600); err != nil {
					t.Fatal(err)
				}
				git(t, dir, "add", "--", name)
			}
			git(t, dir, "commit", "-q", "-m", "push")
			spans = []span{{base: spans[0].head, head: git(t, dir, "rev-parse", "HEAD")}}
		}
		// A push with a whole in its arguments goes through the whole check; the rest run the secrets step, over the
		// range made here, printed as Run prints it.
		if rest, whole := strings.CutPrefix(strings.Join(args, " "), "whole"); !whole {
			r, out, errb := stepRunner(t, dir, []string{"NAMES_FILE=" + privateList(t, "zzqx-no-such-name")})
			if len(args) == 2 {
				r.secretsConfig = args[1]
			}
			code, line := r.secrets(spans, "", "")
			switch code {
			case exitOK:
				fmt.Fprintf(out, "hatch leak: secrets ok%s\n", line)
			case exitRefused:
				fmt.Fprintln(out, "hatch leak: secrets refused")
				fmt.Fprintf(errb, "hatch leak: secrets: %s\n", line)
			default:
				fmt.Fprintf(errb, "hatch leak: secrets: %s\n", line)
			}
			return code, out.String(), errb.String()
		} else {
			args = strings.Fields(rest)
		}
		var out, errb strings.Builder
		environ := append(os.Environ(), RefsVar+"="+spans[0].head+":"+spans[0].base+":"+topic, "NAMES_FILE="+privateList(t, "zzqx-no-such-name"))
		code := Run(context.Background(), dir, environ, append([]string{"--names-list-env", "NAMES_FILE"}, args...), &out, &errb)
		return code, out.String(), errb.String()
	}
	refused := func(what string, pushes []map[string]*string, args ...string) {
		t.Helper()
		code, out, errb := run(pushes, args...)
		if code != exitRefused || !strings.Contains(out, "secrets refused") {
			t.Errorf("%s: exit %d, want the secrets step to refuse the key in src/key.txt\nout %s\nerr %s", what, code, out, errb)
		}
	}
	const flag = "--secrets-config"
	allowed := map[string]*string{"docs/key.txt": new(key)}
	if code, out, errb := run([]map[string]*string{allowed}, "whole", flag, "gate/leaks.toml"); code != exitOK || !strings.Contains(out, "secrets ok") {
		t.Errorf("a key the named rules allow: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if code, out, errb := run([]map[string]*string{allowed}, "whole"); code != exitRefused || !strings.Contains(out, "secrets refused") {
		t.Errorf("the same push with no flag: exit %d, want the secrets step to refuse\nout %s\nerr %s", code, out, errb)
	}
	// A change to the named file with nothing else in it is a push the base's rules pass: it is read from the base.
	if code, out, errb := run([]map[string]*string{{"gate/leaks.toml": rules(".*")}}, flag, "gate/leaks.toml"); code != exitOK || !strings.Contains(out, "secrets ok") {
		t.Errorf("a push that changes only the named file: exit %d\nout %s\nerr %s", code, out, errb)
	}
	secret := map[string]*string{"src/key.txt": new(key)}
	// The named file is a file of the push like any other once the rules are a copy outside the tree: a key added to it is red.
	if code, out, errb := run([]map[string]*string{{"gate/leaks.toml": new(*rules("docs/.*") + key)}}, flag, "gate/leaks.toml"); code != exitRefused || !strings.Contains(out, "secrets refused") {
		t.Errorf("a key added to the named file: exit %d, want the secrets step to refuse\nout %s\nerr %s", code, out, errb)
	}
	refused("a push that widens the named rules for its own key", []map[string]*string{{"gate/leaks.toml": rules(".*"), "src/key.txt": new(key)}}, flag, "gate/leaks.toml")
	// The branch's tip already holds a widened copy and origin/main's is not: the next push's key is still refused.
	refused("a push after one that widened the named rules", []map[string]*string{{"gate/leaks.toml": rules(".*")}, secret}, flag, "gate/leaks.toml")
}
