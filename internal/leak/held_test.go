package leak

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hatch leak passes on hatch secrets's line that names a rule with a path of its own, and names the file as the
// repository holds it, not the copy the scan is given. Run with the real gitleaks.
//
// What it costs when this fails: the push check is green with no word of a rule that reads no commit message.
func TestHatchLeakNamesARuleWithAPathOfItsOwn(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the real gitleaks") //nolint:forbidigo // as the first-push tests: short runs do not build gitleaks, CI proves it
	}
	t.Parallel()
	rules := "[extend]\nuseDefault = true\n\n[[rules]]\nid = \"made-up\"\nregex = '''madeup_[0-9a-f]{32}'''\nkeywords = [\"madeup_\"]\npath = '''\\.p12$'''\n"
	for _, c := range []struct {
		file string
		args []string
	}{
		{".gitleaks.toml", nil},
		{"gate/leaks.toml", []string{"--secrets-config", "gate/leaks.toml"}},
	} {
		base := map[string]*string{"go.mod": new("module example.com/root\n\ngo 1.21\n"), c.file: new(rules)}
		for _, name := range []string{"tools/gitleaks.mod", "tools/gitleaks.sum"} {
			pin, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			base[name] = new(string(pin))
		}
		dir, spans := secretsConfigRepo(t, base, map[string]*string{"a.txt": new("nothing here\n")})
		var out, errb strings.Builder
		environ := append(os.Environ(), RefsVar+"="+spans[0].head+":"+spans[0].base+":"+topic, "NAMES_FILE="+privateList(t, "zzqx-no-such-name"))
		code := Run(context.Background(), dir, environ, append([]string{"--names-list-env", "NAMES_FILE"}, c.args...), &out, &errb)
		want := "hatch secrets: rule made-up of --config " + c.file + " has a path of its own"
		if code != exitOK || !strings.Contains(out.String(), want) {
			t.Errorf("%s: exit %d, want 0 and %q\nout %s\nerr %s", c.file, code, want, out.String(), errb.String())
		}
	}
}
