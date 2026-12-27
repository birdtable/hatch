package leak

import (
	"strings"
	"testing"
)

// hatch leak refuses a path holding gitleaks.toml, or a .gitleaksignore, that the pushed tree holds although the
// push does not change it, and names it. The refusal comes before gitleaks is looked for.
//
// What it costs when this fails: the pre-push check is green over a file gitleaks skips unread.
func TestThePushedTreeIsReadForRefusedPaths(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"gate/gitleaks.toml", "sub/.gitleaksignore"} {
		dir, spans := secretsConfigRepo(t, map[string]*string{path: new("x\n")}, map[string]*string{"a.txt": new("a\n")})
		code, line := configRunner(t, dir).scan(spans, "none-here")
		if code != exitRefused || !strings.Contains(line, `"`+path+`"`) || !strings.Contains(line, "rename it") {
			t.Errorf("%s: %d, %q; want red naming it", path, code, line)
		}
	}
}
