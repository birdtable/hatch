package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rules file hatch leak scans by, the root one or the one --secrets-config names, is held to the checks of a
// config of the tree although gitleaks is given a copy of it: a push may not give it an [extend] path, and a change of
// it is named.
//
// What it costs when this fails: a push lands a rules file that every later push refuses, or changes the rules with
// nothing to tell the reviewer.
func TestAPushedRulesFileOfLeakIsCheckedAndNamed(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the real gitleaks") //nolint:forbidigo // as the first-push tests: short runs do not build gitleaks, CI proves it
	}
	t.Parallel()
	const good = "[extend]\nuseDefault = true\n"
	for _, c := range []struct {
		file, flag, pushed string
		code               int
		want               string
	}{
		{"gate/leaks.toml", "gate/leaks.toml", "[extend]\npath = \"other.toml\"\n", exitRefused, "would loosen"},
		{"gate/leaks.toml", "gate/leaks.toml", good + "# a comment\n", exitOK, `hatch secrets: rules changed: "gate/leaks.toml"`},
		{".gitleaks.toml", "", good + "# a comment\n", exitOK, `hatch secrets: rules changed: ".gitleaks.toml"`},
	} {
		base := map[string]*string{"go.mod": new("module example.com/root\n\ngo 1.21\n"), c.file: new(good)}
		for _, name := range []string{"tools/gitleaks.mod", "tools/gitleaks.sum"} {
			pin, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
			if err != nil {
				t.Fatal(err)
			}
			base[name] = new(string(pin))
		}
		dir, spans := secretsConfigRepo(t, base, map[string]*string{c.file: new(c.pushed)})
		r, out, _ := stepRunner(t, dir, []string{"NAMES_FILE=" + privateList(t, "zzqx-no-such-name")})
		r.secretsConfig = c.flag
		code, line := r.secrets(spans, "", "")
		if got := out.String() + line; code != c.code || !strings.Contains(got, c.want) {
			t.Errorf("%s pushed as %q: exit %d, want %d and %q:\n%s", c.file, c.pushed, code, c.code, c.want, got)
		}
	}
}
