package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// pastCap is text whose patch, added or deleted, is past the 4 MiB the diff read keeps: about 6 MiB of lines.
func pastCap() string {
	return strings.Repeat("a line of ordinary filler text\n", 200_000)
}

// deletionPush makes a repository whose base commit holds a file past the cap, and a second commit that deletes it
// and writes added. It returns the folder and the variable value a hook would give.
func deletionPush(t *testing.T, added map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
	}
	write("data.txt", pastCap())
	git(t, dir, "commit", "-q", "-m", "base")
	base := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "rm", "-q", "data.txt")
	for name, text := range added {
		write(name, text)
	}
	git(t, dir, "commit", "-q", "-m", "remove the data")
	return dir, git(t, dir, "rev-parse", "HEAD") + ":" + base
}

// namesList writes a private-names list of one entry and returns the variable that names it, and the name.
func namesList(t *testing.T) (string, string) {
	t.Helper()
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return "NAMES_FILE=" + list, "zork" + "mid"
}

// A push that only deletes passes public-text and names, though its full patch is past the diff read's cap.
//
// What it costs when this fails: a push that removes a folder of data is red though it publishes nothing.
func TestADeletionPastTheCapPasses(t *testing.T) {
	t.Parallel()
	list, _ := namesList(t)
	dir, refs := deletionPush(t, nil)
	_, out, errb := leak(t, dir, RefsVar+"="+refs, list)
	if !strings.Contains(out, "public-text ok") || !strings.Contains(out, "names ok") {
		t.Errorf("a deletion was not passed:\nout %s\nerr %s", out, errb)
	}
}

// A line added next to a deletion past the cap is still read: its hit is refused by its place and never printed, at
// public-text, and at names for a push public-text passes. The first step that refuses ends the run, so each has a
// push of its own.
//
// What it costs when this fails: a large deletion hides what the same push adds.
func TestAHitNextToADeletionPastTheCapIsRefused(t *testing.T) {
	t.Parallel()
	list, name := namesList(t)
	word := "PD" + "-225"
	for _, c := range []struct{ text, refused, want string }{
		{word, "public-text refused", "notes.txt, line 2: a decision id"},
		{name, "names refused", "notes.txt, line 2: a name on the private list"},
	} {
		dir, refs := deletionPush(t, map[string]string{"notes.txt": "fine\nsay " + c.text + "\n"})
		code, out, errb := leak(t, dir, RefsVar+"="+refs, list)
		if code != 1 || !strings.Contains(out, c.refused) || !strings.Contains(errb, c.want) {
			t.Errorf("%s: exit %d\nout %s\nerr %s", c.refused, code, out, errb)
		}
		if all := out + errb; strings.Contains(all, c.text) {
			t.Errorf("%s: the refusal printed the text it found:\n%s", c.refused, all)
		}
	}
}

// A push that adds past the cap is still red at the cap.
//
// What it costs when this fails: added text the check never read in full passes as clean.
func TestAnAdditionPastTheCapIsStillRed(t *testing.T) {
	t.Parallel()
	list, _ := namesList(t)
	dir, refs := push(t, map[string]string{"data.txt": pastCap()}, "add the data")
	code, out, errb := leak(t, dir, RefsVar+"="+refs, list)
	if code == 0 || strings.Contains(out, "public-text ok") || strings.Contains(out, "names ok") || !strings.Contains(errb, "git printed more than its cap") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}
