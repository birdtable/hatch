package secrets

import (
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A token in the stored text of a commit or a pushed annotated tag, which no patch holds, is red and named by the
// object and the rule, never by its text; the same history with nothing in it is green.
//
// What it costs when this fails: a push publishes a token written into a message, and the scan says it found none.
func TestASecretInACommitOrTagObjectIsFound(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	secret := tokenForTest(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	out := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(testgit.Out(t, dir, append([]string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...))
	}
	base := out("rev-parse", "HEAD")
	// commitAs is a commit of the base's tree on parents, as an object and no more, with message.
	commitAs := func(message string, parents ...string) string {
		args := []string{"commit-tree", base + "^{tree}", "-m", message}
		for _, p := range parents {
			args = append(args, "-p", p)
		}
		return out(args...)
	}
	tag := func(name, message string) string {
		out("tag", "-a", "-m", message, name, base)
		return out("rev-parse", name)
	}
	red := func(name, object string, args ...string) {
		t.Helper()
		code, stdout, stderr := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		all := stdout + stderr
		if code != 1 || !strings.Contains(all, "rule github-pat in "+object) || strings.Contains(all, secret) {
			t.Errorf("%s: exit %d, want 1 naming %q and no token:\n%s", name, code, object, all)
		}
	}
	message := commitAs("text\n\ntoken = "+secret, base)
	red("a message, in a range", "commit "+message, "--range", base+".."+message)
	red("a message, in a ref's history", "commit "+message, "--ref", message)
	side := commitAs("side", base)
	merge := commitAs("merge\n\ntoken = "+secret, base, side)
	red("a merge's message", "commit "+merge, "--range", base+".."+merge)

	header := "tree " + out("rev-parse", base+"^{tree}") + "\nparent " + base + "\nauthor T <t@example.invalid> 1 +0000\ncommitter T <t@example.invalid> 1 +0000\n" +
		"mergetag object " + base + "\n type commit\n tag v0\n \n token = " + secret + "\n\nmerge\n"
	write(t, dir, ".git/merge-object", header)
	mergetag := out("hash-object", "-t", "commit", "-w", "--literally", ".git/merge-object")
	red("a mergetag header", "commit "+mergetag, "--range", base+".."+mergetag)

	held := tag("held", "token = "+secret)
	red("a pushed tag, over an empty range", "tag "+held, "--range", base+".."+base, "--tag", held)
	out("tag", "-a", "-m", "outer", "outer", held)
	red("a tag of a tag", "tag "+held, "--range", base+".."+base, "--tag", out("rev-parse", "outer"))

	// An id that is short, is not there or is no tag object is a wrong call, never passed over.
	for _, id := range []string{held[:12], strings.Repeat("1", 40), base} {
		if code, stdout, stderr := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+".."+base, "--tag", id); code != 2 {
			t.Errorf("--tag %s: exit %d, want 2:\n%s%s", id, code, stdout, stderr)
		}
	}

	clean := commitAs("nothing to see", base)
	if code, stdout, stderr := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+".."+clean, "--tag", tag("plain", "nothing to see")); code != 0 {
		t.Errorf("clean: exit %d:\n%s%s", code, stdout, stderr)
	}
}
