package names

import (
	"fmt"
	"strings"
	"testing"
)

// Over a history, every header of a stored commit past its tree and parents is read against the list: the author's and
// the committer's whole line, and the message of a signed tag a merge copied in. A clean tag merged stays green, and
// no finding prints the name.
//
// What it costs when this fails: a listed name is published in a part of a commit no run reads.
func TestAListedNameInACommitsHeadersIsFound(t *testing.T) {
	t.Parallel()
	const name = "zorblatt"
	const who = "T <t@example.invalid> 1 +0000"
	mergetag := func(said string) string {
		return "mergetag object " + strings.Repeat("1", 40) + "\n type commit\n tag v1\n tagger " + who + "\n \n " + said +
			"\n -----BEGIN PGP SIGNATURE-----\n \n aGVsbG8gd29ybGQ=\n -----END PGP SIGNATURE-----\n"
	}
	for what, c := range map[string]struct{ author, committer, more, want string }{
		"a clean signed tag merged": {who, who, mergetag("a release"), ""},
		"a merged tag's message":    {who, who, mergetag("made with " + name), "header mergetag:6: <name>"},
		"the author's name":         {"Zorblatt <t@example.invalid> 1 +0000", who, "", "header author:1: <name>"},
		"the committer's name":      {who, "Zorblatt <t@example.invalid> 1 +0000", "", "header committer:1: <name>"},
		"the author's address":      {"T <" + name + "@example.invalid> 1 +0000", who, "", "header author:1: <name>"},
		"a header's own name":       {who, who, name + " x\n", "header 5:1: <name>"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			dir := repo(t)
			write(t, dir, "made", fmt.Sprintf("tree %s\nparent %s\nauthor %s\ncommitter %s\n%s\na message\n",
				strings.TrimSpace(gitOut(t, dir, "rev-parse", "HEAD^{tree}")), strings.TrimSpace(gitOut(t, dir, "rev-parse", "HEAD")), c.author, c.committer, c.more))
			gitT(t, dir, "update-ref", "HEAD", strings.TrimSpace(gitOut(t, dir, "hash-object", "-t", "commit", "-w", "--literally", "made")))
			code, out := runNames(t, "", "--list", listFile(t, name), "--dir", dir, "--base", "HEAD~1")
			switch {
			case c.want == "" && code != 0:
				t.Errorf("exit %d, want 0:\n%s", code, out)
			case c.want != "" && (code != 1 || !strings.Contains(out, c.want) || strings.Contains(strings.ToLower(out), name)):
				t.Errorf("exit %d, want 1 with %q and no name:\n%s", code, c.want, out)
			}
		})
	}
}
