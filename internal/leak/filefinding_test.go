package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A secret in a file is refused with the rule, the file and the line, and never the value.
//
// What it costs when this fails: a refusal does not say where to look, or prints what it refused.
func TestASecretInAFileIsNamedByRuleAndPlace(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the real gitleaks") //nolint:forbidigo // as the first-push tests: short runs do not build gitleaks, CI proves it
	}
	t.Parallel()
	value := "ghp" + "_" + "q7Yt2LmX9vRb4KcN8pWz3HsD6fJg1AeU5oTi"
	files := map[string]*string{"key.txt": new("one\ntoken = " + value + "\n")}
	for _, name := range []string{"tools/gitleaks.mod", "tools/gitleaks.sum"} {
		pin, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = new(string(pin))
	}
	dir, refs := unpushed(t, files)
	code, out, errb := stepped(t, dir, []string{"secrets"}, RefsVar+"="+refs, "NAMES_FILE="+namesFile(t))
	if code != 1 || !strings.Contains(out, "secrets refused") || !strings.Contains(errb, "rule github-pat at key.txt:2") || strings.Contains(out+errb, value[4:]) {
		t.Errorf("exit %d, want the secrets step to name rule and place, never the value\n%s%s", code, out, errb)
	}
}
