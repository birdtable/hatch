package leak

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/commithead"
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
		code, out, errb := stepped(t, dir, []string{"public-text", "names"}, RefsVar+"="+refs, list)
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
		{"a block in another header", "public-text", continued("x-note", block("PGP", chance)), "header x-note line 2: "},
		{"a listed name on a base64 line", "names", continued("gpgsig", block("PGP", "ab/"+planted+"/cd")),
			"header gpgsig line 2: a name on the private list"},
	} {
		// The first goes through the whole check, which holds the signature exemption on a stored commit; the rest are
		// read as headers alone.
		if c.name == "a PGP gpgsig" {
			id := rewritten(t, dir, c.extra, "", base, side)
			code, out, errb := leak(t, dir, RefsVar+"="+id+":"+zero, list)
			if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
				t.Errorf("%s: exit %d\nout %s\nerr %s", c.name, code, out, errb)
			}
			git(t, dir, "reset", "-q", "--soft", side)
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			public, private := headerRead(t, dir, side, commitText(side, c.extra, "", base, side))
			found(t, c.step, c.want, public, private)
		})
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
	if code, text := tagged("after", block("PGP", chance)+"\nafter"); code != 1 || !strings.Contains(text, "public-text refused") {
		t.Errorf("text after a tag's block: exit %d\n%s", code, text)
	}
}

// A signature's base64 lines are those of one whole block that ends the text it is in.
//
// What it costs when this fails: a line that only looks like a signature's is not read for ids.
func TestASignatureBlockIsWholeAndAlone(t *testing.T) {
	t.Parallel()
	whole := block("PGP", "abcd")
	open := "-----BEGIN PGP SIGNATURE-----\nabcd"
	mixed := "-----BEGIN SSH SIGNATURE-----\nabcd\n-----END PGP SIGNATURE-----"
	for name, c := range map[string]struct {
		text string
		want int
	}{
		"whole": {whole, 1}, "no end": {open, 0}, "ends as another kind": {mixed, 0}, "text after it": {whole + "\nafter", 0},
	} {
		if got := tagSignature("a release\n" + c.text + "\n"); len(got) != c.want {
			t.Errorf("a tag, %s: %d base64 lines, want %d", name, len(got), c.want)
		}
		if got := headerSignature(commithead.Header{Name: "gpgsig", Text: "gpgsig " + c.text + "\n"}); len(got) != c.want {
			t.Errorf("a gpgsig, %s: %d base64 lines, want %d", name, len(got), c.want)
		}
	}
}
