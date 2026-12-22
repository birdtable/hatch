package leak

import (
	"encoding/hex"
	"strings"
	"testing"
)

// block is an armoured signature of kind around lines, made up.
func block(kind string, lines ...string) string {
	return "-----BEGIN " + kind + " SIGNATURE-----\n" + strings.Join(lines, "\n") + "\n-----END " + kind + " SIGNATURE-----"
}

// continued is the header name with value, continued as git writes it.
func continued(name, value string) string {
	return name + " " + strings.ReplaceAll(value, "\n", "\n ") + "\n"
}

// The three id classes are not read on a base64 line of a signature where git puts one, and every other line, class
// and place is read as before.
//
// What it costs when this fails: a signed commit or tag is refused for the chance letters of its signature, or text
// passes for looking like one.
func TestTheIDClassesAreNotReadOnASignaturesBase64(t *testing.T) {
	t.Parallel()
	chance := "ab+" + milestone + "/+" + bareID + "/cd="
	dir, base := based(t, nil)
	side := apply(t, dir, "side", map[string]*string{"a.txt": new("fine\n")})
	list := "NAMES_FILE=" + namesFile(t)
	signedTag := func(message string) string {
		return "mergetag object " + side + "\n type commit\n tag v1\n tagger a <a@example.com> 1700000000 +0000\n \n " +
			strings.ReplaceAll(message, "\n", "\n ") + "\n"
	}
	run := func(t *testing.T, refs string) (int, string) {
		t.Helper()
		code, out, errb := leak(t, dir, RefsVar+"="+refs, list)
		return code, out + errb
	}
	zero := strings.Repeat("0", 40)
	for _, c := range []struct{ name, step, extra, want string }{
		{"a PGP gpgsig", "", continued("gpgsig", block("PGP", "", chance)), ""},
		{"an SSH gpgsig-sha256", "", continued("gpgsig-sha256", block("SSH", chance)), ""},
		{"a PGP signature in a mergetag", "", signedTag("a release\n" + block("PGP", "", chance)), ""},
		{"an SSH signature in a mergetag", "", signedTag("a release\n" + block("SSH", chance)), ""},
		{"an armour header", "public-text", continued("gpgsig", block("PGP", "Comment: "+milestone, "", chance)),
			"header gpgsig line 2: a milestone id"},
		{"a block with no end", "public-text", continued("gpgsig", "-----BEGIN PGP SIGNATURE-----\n"+chance),
			"header gpgsig line 2: "},
		{"a block that ends as another kind", "public-text", continued("gpgsig", "-----BEGIN PGP SIGNATURE-----\n"+chance+"\n-----END SSH SIGNATURE-----"),
			"header gpgsig line 2: "},
		{"text after a block in a mergetag", "public-text", signedTag(block("PGP", chance) + "\nafter"),
			"header mergetag line 7: "},
		{"text after a block in a gpgsig", "public-text", continued("gpgsig", block("PGP", chance)+"\nafter"),
			"header gpgsig line 2: "},
		{"a block in another header", "public-text", continued("x-note", block("PGP", chance)), "header x-note line 2: "},
		{"a listed name on a base64 line", "names", continued("gpgsig", block("PGP", "ab/"+planted+"/cd")),
			"header gpgsig line 2: a name on the private list"},
	} {
		id := rewritten(t, dir, c.extra, "", base, side)
		code, text := run(t, id+":"+zero)
		t.Run(c.name, func(t *testing.T) {
			if c.want != "" {
				refused(t, c.step, id, code, text, c.want)
			} else if !strings.Contains(text, "public-text ok") || !strings.Contains(text, "names ok") {
				t.Errorf("exit %d\n%s", code, text)
			}
		})
		git(t, dir, "reset", "-q", "--soft", side)
	}

	message := apply(t, dir, "signed\n\n"+block("PGP", chance), nil)
	code, text := run(t, message+":"+zero)
	refused(t, "public-text", message, code, text, "message line ")
	git(t, dir, "reset", "-q", "--soft", side)

	tagged := func(name, message string) (int, string) {
		git(t, dir, "tag", "-a", "-m", message, name)
		return run(t, git(t, dir, "rev-parse", name)+":"+zero+":"+hex.EncodeToString([]byte("refs/tags/"+name)))
	}
	for _, kind := range []string{"PGP", "SSH"} {
		if code, text := tagged("signed-"+kind, "a release\n"+block(kind, chance)); !strings.Contains(text, "public-text ok") {
			t.Errorf("a %s signed tag: exit %d\n%s", kind, code, text)
		}
	}
	if code, text := tagged("no-end", "a release\n-----BEGIN PGP SIGNATURE-----\n"+chance); code != 1 || !strings.Contains(text, "public-text refused") {
		t.Errorf("a tag's block with no end: exit %d\n%s", code, text)
	}
	if code, text := tagged("other-kind", "a release\n-----BEGIN SSH SIGNATURE-----\n"+chance+"\n-----END PGP SIGNATURE-----"); code != 1 || !strings.Contains(text, "public-text refused") {
		t.Errorf("a tag's block that ends as another kind: exit %d\n%s", code, text)
	}
	if code, text := tagged("after", block("PGP", chance)+"\nafter"); code != 1 || !strings.Contains(text, "public-text refused") {
		t.Errorf("text after a tag's block: exit %d\n%s", code, text)
	}
}
