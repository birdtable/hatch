package leak

import (
	"strings"
	"testing"
)

// A base config that could name another file through [extend] is refused, by the ref's name and the reason, and one
// that only takes gitleaks' defaults is the scan's config.
//
// What it costs when this fails: the base ref's rules hand the scan to a file the pushed tree writes.
func TestABaseConfigThatExtendsAPathIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"a path":                "[extend]\npath = \"other.toml\"\n",
		"a path after default":  "[extend]\nuseDefault = true\npath = \"other.toml\"\n",
		"a quoted key":          "[extend]\n\"path\" = \"other.toml\"\n",
		"a url":                 "[extend]\nurl = \"x\"\n",
		"a dotted key":          "extend.path = \"other.toml\"\n",
		"an inline table":       "extend = { path = \"other.toml\" }\n",
		"another letter case":   "[Extend]\nPath = \"other.toml\"\n",
		"a spaced header":       "[ extend ]\npath = \"other.toml\"\n",
		"a lone return":         "# note\rextend.path = \"other.toml\"\n",
		"an escaped header":     "[\"ext\\u0065nd\"]\npath = \"other.toml\"\n",
		"a long escape":         "[\"ext\\U00000065nd\"]\npath = \"other.toml\"\n",
		"a byte escape":         "[\"ext\\x65nd\"]\npath = \"other.toml\"\n",
		"the word in a pattern": "[[rules]]\ndescription = \"we extend it\"\n",
	} {
		dir := repoWithConfig(t, text, "useDefault = true\n")
		got, err := configRunner(t, dir).baseConfig(t.TempDir())
		if got != "" || err == nil || !strings.Contains(err.Error(), "refs/remotes/origin/main has a .gitleaks.toml that is refused") {
			t.Errorf("%s: %q, %v; want refused", name, got, err)
		}
	}
	for name, text := range map[string]string{
		"the defaults":     firstConfig,
		"windows lines":    "[extend]\r\nuseDefault = false\r\n",
		"a comment":        "# extend this with \\u escapes\n[extend]\n# why\nuseDefault=true\n\n[[rules]]\nid = \"a\"\n",
		"no extend at all": "title = \"t\"\n",
	} {
		dir := repoWithConfig(t, text, "useDefault = true\n# changed\n")
		if got, err := configRunner(t, dir).baseConfig(t.TempDir()); got == "" || err != nil {
			t.Errorf("%s: %q, %v; want the config", name, got, err)
		}
	}
}

// The base config go-proc, go-testkit and go-files are described as holding, gitleaks' defaults taken and nothing
// else, is the scan's config.
//
// What it costs when this fails: no push of those libraries is scanned, so none goes through.
func TestTheConfigsInUsePass(t *testing.T) {
	t.Parallel()
	for _, library := range []string{"go-proc", "go-testkit", "go-files"} {
		dir := repoWithConfig(t, "[extend]\nuseDefault = true\n", "useDefault = true\n# changed\n")
		if got, err := configRunner(t, dir).baseConfig(t.TempDir()); got == "" || err != nil {
			t.Errorf("%s: %q, %v; want the config", library, got, err)
		}
	}
}
