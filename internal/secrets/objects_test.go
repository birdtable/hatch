package secrets

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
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

	// git's own tools show nothing past a NUL byte, so an object that holds one is red whatever follows it.
	write(t, dir, ".git/nul-object", "tree "+out("rev-parse", base+"^{tree}")+"\nparent "+base+"\nauthor T <t@example.invalid> 1 +0000\ncommitter T <t@example.invalid> 1 +0000\n\nshown\x00hidden\n")
	nul := out("hash-object", "-t", "commit", "-w", "--literally", ".git/nul-object")
	if code, stdout, stderr := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+".."+nul); code != 1 || !strings.Contains(stdout+stderr, "commit "+nul+" holds a NUL byte") {
		t.Errorf("a NUL byte in a message: exit %d, want 1 naming the commit:\n%s%s", code, stdout, stderr)
	}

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

// The ids git writes into a commit or a tag are no token, whatever word the message holds: one rule of gitleaks
// reads any 40 hex digits as one once its product is named. The same digits anywhere else are read.
//
// What it costs when this fails: a clean commit that names a product is red, or a token is left out as an id.
func TestTheIDsGitWritesAreNotReadAsATokenAndEveryOtherOneIs(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	out := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(testgit.Out(t, dir, append([]string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...))
	}
	const word = "about sourcegraph"
	// Made up and put together at run time.
	token := fmt.Sprintf("%x", sha256.Sum256([]byte("no real token")))[:40]
	base := out("rev-parse", "HEAD")
	tree := out("rev-parse", base+"^{tree}")
	object := func(text string) string {
		write(t, dir, ".git/made-object", text)
		return out("hash-object", "-t", "commit", "-w", "--literally", ".git/made-object")
	}
	const who = "author T <t@example.invalid> 1 +0000\ncommitter T <t@example.invalid> 1 +0000\n"
	scan := func(args ...string) (int, string) {
		t.Helper()
		code, stdout, stderr := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		return code, stdout + stderr
	}
	green := func(name string, args ...string) {
		t.Helper()
		if code, all := scan(args...); code != 0 {
			t.Errorf("%s: exit %d, want 0:\n%s", name, code, all)
		}
	}
	red := func(name, place string, args ...string) {
		t.Helper()
		if code, all := scan(args...); code != 1 || !strings.Contains(all, place) || strings.Contains(all, token) {
			t.Errorf("%s: exit %d, want 1 naming %q and no token:\n%s", name, code, place, all)
		}
	}

	clean := out("commit-tree", tree, "-p", base, "-m", word)
	green("a clean commit", "--range", base+".."+clean)
	side := out("commit-tree", tree, "-p", base, "-m", "side")
	merge := object("tree " + tree + "\nparent " + base + "\nparent " + side + "\n" + who +
		"mergetag object " + side + "\n type commit\n tag v0\n \n " + word + "\n\n" + word + "\n")
	green("a merge of a signed tag", "--range", base+".."+merge)
	out("tag", "-a", "-m", word, "v1", base)
	green("a pushed tag", "--range", base+".."+base, "--tag", out("rev-parse", "v1"))
	green("every ref's history", "--all")

	in := out("commit-tree", tree, "-p", base, "-m", word+"\n\n"+token)
	red("the digits in a message", "rule sourcegraph-access-token in commit "+in, "--range", base+".."+in)
	late := object("tree " + tree + "\nparent " + base + "\n" + who + "parent " + token + "\n\n" + word + "\n")
	red("a parent line out of its place", "in commit "+late, "--range", base+".."+late)
	other := object("tree " + tree + "\nparent " + base + "\n" + who + "mergetag object " + token + "\n type commit\n\n" + word + "\n")
	red("a mergetag that names no parent", "in commit "+other, "--range", base+".."+other)

	out("tag", "-a", "-m", word+"\n\n"+token, "v2", base)
	red("a tag's message, in every ref's history", "in tag "+out("rev-parse", "v2"), "--all")
}

// A tag two names lead to is read once.
func TestATagNamedTwiceIsReadOnce(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	who := []string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "tag.gpgsign=false"}
	out := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(testgit.Out(t, dir, append(who, args...)...))
	}
	out("tag", "-a", "-m", "inner", "inner", "HEAD")
	inner := out("rev-parse", "inner")
	out("tag", "-a", "-m", "outer", "outer", inner)
	outer := out("rev-parse", "outer")
	g, err := gitrun.Open(time.Minute, maxOutput)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tagObjects(t.Context(), g, dir, []string{outer, inner, outer})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, o := range got {
		ids = append(ids, o.id)
	}
	if want := []string{outer, inner}; !slices.Equal(ids, want) {
		t.Errorf("read %v, want %v", ids, want)
	}
}

// An object whose text puts another file type's mark where gitleaks looks for one is scanned as text: the token in
// it is found. The marks are a tar file's, at byte 257, and a DICOM file's, at byte 128.
//
// What it costs when this fails: gitleaks takes the object for a binary file, skips it and ends green.
func TestAnObjectWithAnotherFileTypesMarkIsStillRead(t *testing.T) {
	t.Parallel()
	markedObjects(t, map[string]int{"ustar": 257, "DICM": 128})
}

// markedObjects makes, for each mark, a commit and an annotated tag whose text as the scan writes it holds the mark at
// that byte, ahead of a made-up token, and wants a built hatch to name the object and the rule of each.
func markedObjects(t *testing.T, marks map[string]int) {
	t.Helper()
	bin := realGitleaksInPush(t)
	hatch := hatchBinary(t)
	secret := tokenForTest(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", base+"^{tree}"))
	const who = "T <t@example.invalid> 1 +0000\n"
	heads := map[string]string{
		"commit": "tree " + tree + "\nparent " + base + "\nauthor " + who + "committer " + who + "\n",
		"tag":    "object " + base + "\ntype commit\ntag v\ntagger " + who + "\n",
	}
	for mark, at := range marks {
		for kind, head := range heads {
			filler := at - len(withoutGitIDs(kind, []byte(head)))
			if filler < 0 {
				t.Fatalf("%s: the headers of a %s reach past byte %d", mark, kind, at)
			}
			write(t, dir, ".git/made-object", head+strings.Repeat("a", filler)+mark+"\n\ntoken = "+secret+"\n")
			id := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "-t", kind, "-w", "--literally", ".git/made-object"))
			args := []string{"secrets", "--gitleaks", bin, "--dir", dir, "--range", base + ".." + id}
			if kind == "tag" {
				args = []string{"secrets", "--gitleaks", bin, "--dir", dir, "--range", base + ".." + base, "--tag", id}
			}
			code, all := runHatch(t, hatch, args...)
			if code != 1 || !strings.Contains(all, "rule github-pat in "+kind+" "+id) || strings.Contains(all, secret) {
				t.Errorf("%s in a %s: exit %d, want 1 naming it and no token:\n%s", mark, kind, code, all)
			}
		}
	}
}

// runHatch runs the built program and returns its exit code and output.
func runHatch(t *testing.T, hatch string, args ...string) (int, string) {
	t.Helper()
	res, err := proc.Run(t.Context(), proc.Cmd{Path: hatch, Args: args, Env: os.Environ(), Timeout: 5 * time.Minute, MaxOutput: 1 << 20, Drain: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return res.Code, string(res.Stdout) + string(res.Stderr)
}

// The furthest offset a mark is read at: an ISO image's, at byte 32769.
//
// What it costs when this fails: the padding ahead of an object is too short, and gitleaks skips the object.
func TestTheFurthestMarkIsPassedToo(t *testing.T) {
	t.Parallel()
	markedObjects(t, map[string]int{"CD001": 32769})
}

// A short object in which the near padding alone would put CD001 at byte 32769 of the file.
//
// What it costs when this fails: an object just under the far offset gets the short padding, and gitleaks skips it.
func TestAMarkTheShortPaddingWouldMoveOntoTheFarOffsetIsPassed(t *testing.T) {
	t.Parallel()
	markedObjects(t, map[string]int{"CD001": 32769 - nearPadding})
}

// A commit too long for one chunk of gitleaks is counted to the byte, with blank lines in it and without.
//
// What it costs when this fails: a clean push with a long message is refused, or the end of one goes unread.
func TestALongObjectIsCountedExactlyAndReadToItsEnd(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	secret := tokenForTest(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", base+"^{tree}"))
	for name, line := range map[string]string{"no blank line": "some plain words here\n", "blank lines": "some plain words here\n\n"} {
		long := strings.Repeat(line, 250_000/len(line))
		for tail, want := range map[string]int{"": 0, "token = " + secret + "\n": 1} {
			write(t, dir, ".git/long-message", long+tail)
			id := strings.TrimSpace(testgit.Out(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit-tree", tree, "-p", base, "-F", ".git/long-message"))
			code, stdout, stderr := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+".."+id)
			all := stdout + stderr
			if code != want || strings.Contains(all, secret) || (want == 1 && !strings.Contains(all, "rule github-pat in commit "+id)) {
				t.Errorf("%s, %d bytes of tail: exit %d, want %d:\n%s", name, len(tail), code, want, all)
			}
		}
	}
}

// An object gitleaks does not read whole is red and named, whatever the reason it passed over it.
//
// What it costs when this fails: a skipped object is green.
func TestAnObjectGitleaksDoesNotReadIsRedByName(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	commit(t, dir, "read", map[string]string{"a.txt": "two\n"})
	commit(t, dir, unreadMark, map[string]string{"a.txt": "three\n"})
	skipped := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	code, stdout, stderr := runSecrets(t, "--gitleaks", self(t), "--config", config(t, "two"), "--dir", dir, "--range", base+".."+skipped)
	if all := stdout + stderr; code != 1 || !strings.Contains(all, "gitleaks did not read commit "+skipped) {
		t.Errorf("exit %d, want 1 naming the commit:\n%s", code, all)
	}
}
