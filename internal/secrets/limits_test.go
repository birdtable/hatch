package secrets

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/testgit"
)

// A range is counted from git's patch as it is written, with no bound on its size.
//
// What it costs when this fails: a repository whose history has grown past a bound is red for its size alone.
func TestARangeIsCountedWithNoBoundOnItsPatch(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": strings.Repeat("a line of text\n", 100)})
	g, err := gitrun.Open(gitTimeout, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	n, err := rangeCount(context.Background(), g, dir, emptyTreeSHA1, "HEAD")
	if err != nil || n != 1 {
		t.Fatalf("a range of one commit: %d commits, %v, want 1", n, err)
	}
}

// A patch of more than the old 1 GiB bound is counted right, written in chunks that cut its lines anywhere, and
// is not held: the count's own allocation stays far under the patch's size.
//
// What it costs when this fails: a commit is counted twice or not at all where a chunk ends inside a line, or the
// count holds the patch it reads, so a large history costs its size in memory.
func TestAPatchOverTheOldBoundIsCountedWithoutBeingHeld(t *testing.T) { //nolint:paralleltest // TotalAlloc is the whole process's: a parallel test would add to the figure this one reads
	// Not parallel: TotalAlloc is the whole process's, and parallel tests are paused until the serial ones finish, so
	// nothing else allocates while this one reads its figure.
	// One commit: its line, a deleted file (no count), then a file with two hunks (counts once).
	one := "commit 0123456789abcdef0123456789abcdef01234567\n" +
		"diff --git a/gone.txt b/gone.txt\ndeleted file mode 100644\n@@ -1 +0,0 @@\n-gone\n" +
		"diff --git a/kept.txt b/kept.txt\n@@ -0,0 +1,2 @@\n+first\n+second\n@@ -5 +6 @@\n-x\n+y\n"
	body := []byte(one + strings.Repeat("+a line of text that is added, long enough to make the patch large\n", 1<<14))
	rounds := int((int64(1)<<30+1<<20)/int64(len(body))) + 1
	var c patchCount
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	// Chunks of 7919 bytes, a prime, so a cut falls inside each kind of line over the run.
	const chunk = 7919
	for range rounds {
		for rest := body; len(rest) > 0; {
			k := min(chunk, len(rest))
			if _, err := c.Write(rest[:k]); err != nil {
				t.Fatal(err)
			}
			rest = rest[k:]
		}
	}
	runtime.ReadMemStats(&after)
	if got := c.finish(); got != rounds {
		t.Errorf("counted %d commits of %d", got, rounds)
	}
	if c.read <= 1<<30 {
		t.Errorf("the patch was %d bytes, want more than 1 GiB", c.read)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 64<<20 {
		t.Errorf("the count allocated %d bytes for a patch of %d: it holds the patch", grown, c.read)
	}
}

// A regular file in the root that a --config names passes the path refusal, in
// each mode here that reads it; a root file no --config names and a file in a
// folder stay red.
//
// What it costs when this fails: a repository with its own rules file is red
// for ever, or a file gitleaks skips unread passes because some config was named.
func TestOnlyTheRootFileAConfigNamesPassesThePathRefusal(t *testing.T) {
	t.Parallel()
	// The fake gitleaks reads its mode from the config's text: "under" counts 1.
	dir := repo(t, map[string]string{".gitleaks.toml": "under\n"})
	named := filepath.Join(dir, ".gitleaks.toml")
	for _, mode := range [][]string{{"--all"}, {"--ref", "HEAD"}, {"--tree"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", self(t), "--dir", dir, "--config", named}, mode...)...)
		if code != 0 {
			t.Errorf("the named root file, %v: exit %d, want 0:\n%s%s", mode, code, out, errb)
		}
	}
	refused := func(name, conf, path string) {
		code, out, errb := runSecrets(t, "--gitleaks", self(t), "--dir", dir, "--config", conf, "--ref", "HEAD")
		if code != 1 || !strings.Contains(errb, `"`+path+`" holds gitleaks.toml`) {
			t.Errorf("%s: exit %d, want red for %s:\n%s%s", name, code, path, out, errb)
		}
	}
	refused("a root file no --config names", config(t, "under"), ".gitleaks.toml")
	outside := filepath.Join(t.TempDir(), ".gitleaks.toml")
	if err := os.WriteFile(outside, []byte("under\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a --config outside the root with the root file's name", outside, ".gitleaks.toml")
	commit(t, dir, "another", map[string]string{"sub/.gitleaks.toml": "under\n"})
	refused("a file in a folder beside the named root file", named, "sub/.gitleaks.toml")
	refused("a file in a folder that --config names", filepath.Join(dir, "sub", ".gitleaks.toml"), "sub/.gitleaks.toml")
}

// A named root link is red, and so is a named regular file that a commit of
// what is scanned leaves as a link.
//
// What it costs when this fails: a link under the rules file's name passes the
// scan because the file on disk, or the --config, looks right.
func TestANamedRulesFileThatIsOrWasALinkIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"rules": "one\n"})
	link := filepath.Join(dir, ".gitleaks.toml")
	if err := os.Symlink("rules", link); err != nil {
		t.Skipf("this system makes no link here: %v", err)
	}
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "link")
	code, out, errb := runSecrets(t, "--gitleaks", self(t), "--dir", dir, "--config", link, "--ref", "HEAD")
	if code != 1 || !strings.Contains(errb, "holds gitleaks.toml") {
		t.Errorf("a named link: exit %d, want red by name:\n%s%s", code, out, errb)
	}
	// A regular file in its place on disk leaves the link in history.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "a file", map[string]string{".gitleaks.toml": "two\n"})
	code, out, errb = runSecrets(t, "--gitleaks", self(t), "--dir", dir, "--config", link, "--ref", "HEAD")
	if code != 1 || !strings.Contains(errb, "left as no regular file") {
		t.Errorf("a named file that history holds as a link: exit %d, want red:\n%s%s", code, out, errb)
	}
}

// A commit that deletes the named root file passes: nothing is left under the
// name for gitleaks to skip.
//
// What it costs when this fails: a repository that once removed its rules file
// is red in every range that holds the removal.
func TestACommitThatDeletesTheNamedRulesFilePasses(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{".gitleaks.toml": "under\n"})
	gitT(t, dir, "rm", "-q", ".gitleaks.toml")
	commit(t, dir, "gone", map[string]string{"b.txt": "text\n"})
	// The file --config names is on disk again, and no commit of the range adds it.
	named := filepath.Join(dir, ".gitleaks.toml")
	if err := os.WriteFile(named, []byte("under\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := runSecrets(t, "--gitleaks", self(t), "--dir", dir, "--config", named, "--range", "HEAD~1..HEAD")
	if code != 0 {
		t.Errorf("a deletion of the named file: exit %d, want 0:\n%s%s", code, out, errb)
	}
}

// A named regular file that a commit of what is scanned leaves as a submodule
// is red. The entry is written to the index, so every system makes it.
//
// What it costs when this fails: a submodule under the rules file's name passes
// the scan because the file on disk looks right.
func TestANamedRulesFileThatWasASubmoduleIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	head := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	gitT(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+head+",.gitleaks.toml")
	gitT(t, dir, "commit", "-q", "-m", "submodule")
	commit(t, dir, "a file", map[string]string{".gitleaks.toml": "two\n"})
	named := filepath.Join(dir, ".gitleaks.toml")
	code, out, errb := runSecrets(t, "--gitleaks", self(t), "--dir", dir, "--config", named, "--ref", "HEAD")
	if code != 1 || !strings.Contains(errb, "left as no regular file") {
		t.Errorf("a named file that history holds as a submodule: exit %d, want red:\n%s%s", code, out, errb)
	}
}

// A range or a staged change that adds the file --config names, which its base does not
// hold, is red, in any folder and whatever the file's name. A change of a file the base holds
// is scanned with the base's copy (TestARangeScansWithTheBaseConfigAndNeverThePushedOne). The modes
// that read it as part of a whole history or tree pass it (TestOnlyTheRootFileAConfigNamesPassesThePathRefusal),
// and so does its deletion (TestACommitThatDeletesTheNamedRulesFilePasses).
//
// What it costs when this fails: a pull request brings the rule that lets its
// own secret through the scan of its range.
func TestARangeOrStagedAddOfTheNamedRulesFileIsRed(t *testing.T) {
	t.Parallel()
	for _, name := range []string{".gitleaks.toml", "rules.toml", "ci/rules.toml"} {
		dir := repo(t, map[string]string{"a.txt": "one\n"})
		named := filepath.Join(dir, name)
		red := func(row string, mode ...string) {
			t.Helper()
			code, out, errb := runSecrets(t, append([]string{"--gitleaks", self(t), "--dir", dir, "--config", named}, mode...)...)
			if code != 1 || !strings.Contains(errb, `"`+name+`" is in the work tree, and the base`) {
				t.Errorf("%s, %s: exit %d, want red for a config the base does not hold:\n%s%s", name, row, code, out, errb)
			}
		}
		commit(t, dir, "added", map[string]string{name: "under\n"})
		red("a range that adds it", "--range", "HEAD~1..HEAD")
		dir = repo(t, map[string]string{"a.txt": "one\n"})
		named = filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(named), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(named, []byte("under\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitT(t, dir, "add", name)
		red("a staged add of it", "--staged")
	}
}

// A range or a staged change is red when a --config in the work tree names
// another file by [extend] path, which gitleaks reads from the tree and the
// change could loosen. useDefault alone passes, and so does the whole history.
//
// What it costs when this fails: a pull request allow-lists its own secret in
// the file its rules extend.
func TestARangeScanRefusesAConfigThatExtendsAPath(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{
		"ci/rules.toml": "under\n[extend]\npath = \"ci/base.toml\"\n",
		"ci/base.toml":  "# base\n",
		"ci/own.toml":   "under\n[extend]\nuseDefault = true\n",
	})
	scan := func(conf string, mode ...string) (int, string) {
		t.Helper()
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", self(t), "--dir", dir, "--config", filepath.Join(dir, "ci", conf)}, mode...)...)
		return code, out + errb
	}
	commit(t, dir, "loosened", map[string]string{"ci/base.toml": "# base, loosened\n"})
	red := func(row string, mode ...string) {
		t.Helper()
		if code, out := scan("rules.toml", mode...); code != 1 || !strings.Contains(out, "its [extend] table") {
			t.Errorf("%s: exit %d, want red for the [extend] table:\n%s", row, code, out)
		}
	}
	red("a range that changes the extended file", "--range", "HEAD~1..HEAD")
	if code, out := scan("rules.toml", "--ref", "HEAD~1"); code != 0 {
		t.Errorf("the history, the control: exit %d:\n%s", code, out)
	}
	if code, out := scan("own.toml", "--range", "HEAD~1..HEAD"); code != 0 {
		t.Errorf("useDefault alone, the control: exit %d:\n%s", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "ci", "base.toml"), []byte("# again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", "ci/base.toml")
	red("a staged change of the extended file", "--staged")
}

// A --config outside the work tree whose [extend] path leads into it is
// followed: a range or a staged change of that file is red, however the path is
// written. An outside config that extends nothing of the tree passes as before,
// whatever else it holds.
//
// What it costs when this fails: a caller's own rules extend a file of the
// repository, and a pull request loosens it past its own scan.
func TestARangeThatChangesWhatAnOutsideConfigExtendsIsRed(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"ci/base.toml": "# base\n"})
	commit(t, dir, "loosened", map[string]string{"ci/base.toml": "# base, loosened\n"})
	beside := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(beside, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	scan := func(conf string) (int, string) {
		t.Helper()
		code, out, errb := runSecrets(t, "--gitleaks", self(t), "--dir", dir, "--config", conf, "--range", "HEAD~1..HEAD")
		return code, out + errb
	}
	absolute := filepath.ToSlash(filepath.Join(dir, "ci", "base.toml"))
	through := write("through.toml", "[extend]\npath = 'ci/base.toml'\n")
	for row, body := range map[string]string{
		"a relative path":  "under\n[extend]\npath = \"ci/base.toml\"\n",
		"an absolute path": "under\n[extend]\npath = '" + absolute + "'\n",
		"a dotted key":     "under\nextend.path = \"ci/base.toml\"\n",
		"an inline table":  "under\nextend = { path = \"ci/base.toml\" }\n",
		"through a second": "under\n[extend]\npath = '" + filepath.ToSlash(through) + "'\n",
		"quoted keys":      "under\n[\"extend\"]\n'path' = \"ci/base.toml\"\n",
	} {
		if code, out := scan(write("red.toml", body)); code != 1 || !strings.Contains(out, `"ci/base.toml" is named by --config`) {
			t.Errorf("%s: exit %d, want red for the extended file:\n%s", row, code, out)
		}
	}
	// A key spelled with an escape is not read, so the config is refused.
	for row, body := range map[string]string{
		"an escaped table":      "under\n[\"ext\\u0065nd\"]\npath = \"ci/base.toml\"\n",
		"an escaped dotted key": "under\n\"ext\\x65nd\".path = \"ci/base.toml\"\n",
		"an escaped path key":   "under\n[extend]\n\"p\\u0061th\" = \"ci/base.toml\"\n",
		"an escape inline":      "under\nextend = { \"p\\U00000061th\" = \"ci/base.toml\" }\n",
	} {
		if code, out := scan(write("escaped.toml", body)); code != 1 || !strings.Contains(out, "cannot be read here") {
			t.Errorf("%s: exit %d, want red for a key that cannot be read:\n%s", row, code, out)
		}
	}
	other := write("other.toml", "# other\n")
	for row, body := range map[string]string{
		"a path outside the tree": "under\n[extend]\npath = '" + filepath.ToSlash(other) + "'\n",
		"useDefault and disabled": "under\n[extend]\nuseDefault = true\ndisabledRules = [\"x\"]\n",
		"a rule's own path":       "under\n[[rules]]\nid = \"a\"\npath = \"ci/base.toml\"\n",
		"an escape in a value":    "under\n[[rules]]\nid = \"a\"\nregex = \"\\\\x41\"\nkeywords = [\"\\u0041\"]\n",
	} {
		if code, out := scan(write("green.toml", body)); code != 0 {
			t.Errorf("%s, the control: exit %d, want 0:\n%s", row, code, out)
		}
	}
}
