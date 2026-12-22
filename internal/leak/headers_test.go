package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rewritten makes dir's HEAD a commit of HEAD's tree over parents, with extra headers after the committer's, and
// returns its id. tail ends the committer's line, for a line git would not write.
func rewritten(t *testing.T, dir, extra, tail string, parents ...string) string {
	t.Helper()
	text := commitText(git(t, dir, "rev-parse", "HEAD^{tree}"), extra, tail, parents...)
	f := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	id := git(t, dir, "hash-object", "-t", "commit", "-w", "--literally", f)
	git(t, dir, "reset", "-q", "--soft", id)
	return id
}

// mergetag is the header git writes for a merged signed tag of the commit id, its message holding line, which is the
// header's sixth.
func mergetag(id, line string) string {
	return "mergetag object " + id + "\n type commit\n tag v1\n tagger a <a@example.com> 1700000000 +0000\n \n " + line +
		"\n -----BEGIN PGP SIGNATURE-----\n \n iQEzBAABCAAdFiEE\n -----END PGP SIGNATURE-----\n"
}

// commitText is the text of a commit object of tree, with extra headers and a tail on its committer line.
func commitText(tree, extra, tail string, parents ...string) string {
	text := "tree " + tree + "\n"
	for _, p := range parents {
		text += "parent " + p + "\n"
	}
	return text + "author a <a@example.com> 1700000000 +0000\ncommitter a <a@example.com> 1700000000 +0000" + tail + "\n" +
		extra + "\nmessage\n"
}

// A commit's headers past its tree and parents are read by both text steps, and refused by the commit, the header
// and the line.
//
// What it costs when this fails: a tag's message, or any other header, publishes a name or a home path unread.
func TestACommitsOtherHeadersAreRead(t *testing.T) {
	t.Parallel()
	dir, base := based(t, nil)
	side := apply(t, dir, "side", map[string]*string{"a.txt": new("fine\n")})
	for _, c := range []struct{ name, step, extra, tail, want string }{
		{"a name in a merged tag", "names", mergetag(side, "about "+planted), "",
			"header mergetag line 6: a name on the private list"},
		{"a home path in one", "public-text", mergetag(side, strings.TrimSpace(plantedHome)), "",
			"header mergetag line 6: a home folder path"},
		{"a header git does not know", "names", "x-note first\n " + planted + "\n", "",
			"header x-note line 2: a name on the private list"},
		{"a header whose name is a hit", "names", "x-" + planted + " y\n", "",
			"header 6 line 1: a name on the private list"},
		{"after the committer's time", "names", "", " " + planted,
			"header committer line 1: a name on the private list"},
	} {
		// The first goes through the whole check, which holds that the text steps read the headers at all; the rest
		// are read as headers alone.
		if c.name == "a name in a merged tag" {
			bad := rewritten(t, dir, c.extra, c.tail, base, side)
			code, out, errb := pushed(t, dir, "")
			refused(t, c.step, bad, code, out+errb, c.want)
			git(t, dir, "reset", "-q", "--soft", side)
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			public, private := headerRead(t, dir, side, commitText(side, c.extra, c.tail, base, side))
			found(t, c.step, c.want, public, private)
		})
	}
	// A merge of a signed tag that holds nothing listed passes both steps, or no signed tag could be merged.
	rewritten(t, dir, mergetag(side, "a release"), "", base, side)
	_, out, errb := steppedPush(t, dir, "", "public-text", "names")
	for _, step := range []string{"public-text", "names"} {
		if !strings.Contains(out, "hatch leak: "+step+" ok") {
			t.Errorf("a clean signed tag, want %s ok:\n%s%s", step, out, errb)
		}
	}
}
