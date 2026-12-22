package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// exemptRepo makes a repository whose base commit, origin/main, holds base's files, and a second commit over it that
// writes pushed's, and returns the folder and the variable value a hook would give.
func exemptRepo(t *testing.T, base, pushed map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	write := func(files map[string]string) {
		for name, text := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		git(t, dir, "add", "-A")
	}
	write(map[string]string{"README": "hello\n"})
	write(base)
	git(t, dir, "commit", "-q", "-m", "base")
	b := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "update-ref", "refs/remotes/origin/main", b)
	write(pushed)
	git(t, dir, "commit", "-q", "-m", "change")
	return dir, git(t, dir, "rev-parse", "HEAD") + ":" + b
}

// blobID is the id git gives text as a blob in dir.
func blobID(t *testing.T, dir, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return git(t, dir, "hash-object", "--no-filters", p)
}

// privateList writes a private-names list outside any work tree that holds word, and returns its path.
func privateList(t *testing.T, word string) string {
	t.Helper()
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte(word+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return list
}

// The strings are joined at run time so this file holds none of what the check refuses.
var (
	decision = "PD" + "-225"
	private  = "zork" + "mid"
)

// An entry the push itself adds or changes exempts nothing in that push: the list is read at the base ref alone,
// so public-text refuses the file as it would with no entry, and no step names it as left out.
//
// What it costs when this fails: any push writes its own exemption and publishes what public-text refuses.
func TestAPushedExemptionExemptsNothing(t *testing.T) {
	t.Parallel()
	text := "fine\nsee " + decision + "\n"
	for name, base := range map[string]map[string]string{
		"no list at the base":       {},
		"another entry at the base": {exemptFile: "# kept\n" + strings.Repeat("0", 40) + " other.bin\n"},
	} {
		probe := t.TempDir()
		gittest.Init(t, probe, "-b", "main")
		id := blobID(t, probe, text)
		dir, refs := exemptRepo(t, base, map[string]string{"notes.txt": text, exemptFile: id + " notes.txt\n"})
		if got := blobID(t, dir, text); got != id {
			t.Fatalf("%s: the blob id moved between repositories: %s, %s", name, id, got)
		}
		code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
		if code != 1 || strings.Contains(out, "exempt refused") {
			t.Errorf("%s: a pushed exemption must exempt nothing and leave the refusal to public-text: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
		if strings.Contains(out, "public-text ok") {
			t.Errorf("%s: public-text passed a file whose entry was not read clean:\n%s", name, out)
		}
		if strings.Contains(out+errb, "left out") {
			t.Errorf("%s: the run named a pushed exemption as applied:\n%s%s", name, out, errb)
		}
	}
}

// A file at an exempted path whose blob is not the exempted one is read again, by public-text and by names; the
// exempted blob itself is left out by both, and each step's line names its path and blob id.
//
// What it costs when this fails: an exemption for one reviewed file becomes an exemption for anything later
// written at its path.
func TestAChangedBlobUnderAnExemptedPathIsReadAgain(t *testing.T) {
	t.Parallel()
	reviewed := "bytes\n" + decision + " " + private + "\n"
	changed := reviewed + "more " + decision + " " + private + "\n"
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	id := blobID(t, probe, reviewed)
	list := privateList(t, private)
	base := map[string]string{exemptFile: id + " plugins/p/plugin.wasm\n"}

	dir, refs := exemptRepo(t, base, map[string]string{"plugins/p/plugin.wasm": changed})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+list)
	if code != 1 || !strings.Contains(out, "public-text refused") || !strings.Contains(errb, "plugins/p/plugin.wasm, line 2: a decision id") {
		t.Errorf("a changed blob must be read again: exit %d\nout %s\nerr %s", code, out, errb)
	}

	dir, refs = exemptRepo(t, base, map[string]string{"plugins/p/plugin.wasm": reviewed})
	_, out, errb = leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+list)
	named := "plugins/p/plugin.wasm at blob " + id
	for _, step := range []string{"public-text", "names"} {
		if !strings.Contains(out, "hatch leak: "+step+" ok") || !strings.Contains(lineOf(out, step+" ok"), named) {
			t.Errorf("the exempted blob passes %s and is named: \nout %s\nerr %s", step, out, errb)
		}
	}
}

// A range that adds a file past go-gitrun's 4 MiB cap is exit 2, and passes public-text and names when the base ref
// exempts that file at that blob.
//
// What it costs when this fails: a pinned binary past the cap never pushes, or one passes unread unexempted.
func TestAFilePastTheCapPassesOnlyWhenExempted(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("abcdefghijklmnopqrstuvwxyz0123456789\n", 5<<20/37)
	files := map[string]string{"plugins/p/plugin.wasm": big, "small.txt": "fine\n"}

	dir, refs := exemptRepo(t, nil, files)
	code, out, errb := leak(t, dir, RefsVar+"="+refs)
	if code != 2 || !strings.Contains(errb, "public-text: the range's diff cannot be read") {
		t.Errorf("past the cap unexempted is exit 2: exit %d\nout %s\nerr %s", code, out, errb)
	}

	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	id := blobID(t, probe, big)
	dir, refs = exemptRepo(t, map[string]string{exemptFile: id + " plugins/p/plugin.wasm\n"}, files)
	_, out, errb = leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	for _, step := range []string{"public-text", "names"} {
		if !strings.Contains(lineOf(out, step+" ok"), "plugins/p/plugin.wasm at blob "+id) {
			t.Errorf("exempted, the file passes %s and is named:\nout %s\nerr %s", step, out, errb)
		}
	}
}

// An exempted file's path is still read: only its content is left out. A path that is a hit is named in the
// left-out note by its number in the diff, never printed.
//
// What it costs when this fails: an exemption publishes a private name in a path, or the note prints it.
func TestAnExemptedFilesPathIsStillRead(t *testing.T) {
	t.Parallel()
	p := "plugins/" + decision + "-" + private + "/plugin.wasm"
	probe := t.TempDir()
	gittest.Init(t, probe, "-b", "main")
	id := blobID(t, probe, "bytes\n")
	dir, refs := exemptRepo(t, map[string]string{exemptFile: id + " " + p + "\n"}, map[string]string{p: "bytes\n"})
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+privateList(t, private))
	if code != 1 || !strings.Contains(errb, "the path of file 1 of the diff: a decision id") {
		t.Errorf("the path is read: exit %d\nout %s\nerr %s", code, out, errb)
	}
	if !strings.Contains(errb, "file 1 of the diff at blob "+id) {
		t.Errorf("the left-out note names the file by its number:\nerr %s", errb)
	}
	for _, word := range []string{decision, private} {
		if strings.Contains(out, word) || strings.Contains(errb, word) {
			t.Errorf("an exempted path that is a hit printed %q:\nout %s\nerr %s", word, out, errb)
		}
	}
}

// A base list that is no regular file, or has a malformed line, is exit 2 at public-text, never a pass.
//
// What it costs when this fails: a list nobody can read is taken as exempting what it might name.
func TestABaseExemptListThatCannotBeReadIsExit2(t *testing.T) {
	t.Parallel()
	zeros := strings.Repeat("0", 40)
	for name, text := range map[string]string{
		"a short id":      "abc notes.txt\n",
		"no path":         zeros + "\n",
		"a glob":          zeros + " plugins/*/plugin.wasm\n",
		"a dot-dot":       zeros + " ../notes.txt\n",
		"a leading slash": zeros + " /notes.txt\n",
		"the path twice":  zeros + " notes.txt\n" + strings.Repeat("1", 40) + " notes.txt\n",
		"upper-case hex":  strings.Repeat("A", 40) + " notes.txt\n",
		"a sha256 length": strings.Repeat("0", 64) + " notes.txt\n",
	} {
		// Every shape is refused by the parser; one goes through the whole check.
		if _, err := parseExemptions(text, 40); err == nil {
			t.Errorf("%s: parsed, want refused", name)
		}
		if name != "a short id" {
			continue
		}
		dir, refs := exemptRepo(t, map[string]string{exemptFile: text}, map[string]string{"notes.txt": "fine\n"})
		code, out, errb := leak(t, dir, RefsVar+"="+refs)
		if code != 2 || !strings.Contains(errb, "exempt: "+exemptFile+" at refs/remotes/origin/main is refused") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "target"), []byte(zeros+" notes.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(dir, exemptFile)); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "base")
	b := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "update-ref", "refs/remotes/origin/main", b)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("fine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "change")
	code, out, errb := leak(t, dir, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+b)
	if code != 2 || !strings.Contains(errb, "is no regular file") {
		t.Errorf("a symlinked list: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

func TestParseExemptions(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("a", 40)
	got, err := parseExemptions("# c\n\n"+id+" a dir/with space.bin\r\n  # indented\n", 40)
	if err != nil || len(got) != 1 || got[0] != (exemption{"a dir/with space.bin", id}) {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := parseExemptions(id+" x\n", 64); err == nil {
		t.Error("a sha1 id in a sha256 repository must be malformed")
	}
	for _, p := range []string{"a//b", "a/./b", "a/", ".git/config", "a/.GIT/x", " a", "a\tb", `a\b`, "a?", "[a]"} {
		if _, err := parseExemptions(id+" "+p+"\n", 40); err == nil {
			t.Errorf("%q must be malformed", p)
		}
	}
}

// lineOf is the line of out that holds want, or "".
func lineOf(out, want string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, want) {
			return l
		}
	}
	return ""
}
