package secrets

import (
	"path/filepath"
	"strings"
	"testing"
)

// mergeSetup is a repository whose main holds a root .gitleaks.toml and a.txt,
// with a branch "feature" cut from it, and the caller's --config outside the
// work tree, so the root file is a path of the range and no rules of the scan.
func mergeSetup(t *testing.T) (dir, config string) {
	t.Helper()
	dir = repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": "# one\n"})
	config = filepath.Join(t.TempDir(), "rules.toml")
	write(t, filepath.Dir(config), filepath.Base(config), "title = \"rules\"\n\n[extend]\nuseDefault = true\n")
	gitT(t, dir, "checkout", "-q", "-b", "feature")
	return dir, config
}

// A branch that merges a main whose .gitleaks.toml changed is not refused for
// main's change: a merge's paths are those where its file differs from every
// parent's, and the merge's file is main's.
//
// What it costs when this fails: a branch that brings main up to date is red on
// a file it never wrote, and the only way out is a force push, which the fleet
// does not make.
func TestAMergeOfMainThatChangedTheRulesFileIsNotRefusedForIt(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir, config := mergeSetup(t)
	commit(t, dir, "feature", map[string]string{"f.txt": "feature\n"})
	gitT(t, dir, "checkout", "-q", "main")
	commit(t, dir, "main moves the rules", map[string]string{".gitleaks.toml": "# two\n"})
	gitT(t, dir, "checkout", "-q", "feature")
	gitT(t, dir, "merge", "-q", "--no-ff", "main", "-m", "merge main")
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--config", config, "--dir", dir, "--range", "main..feature")
	if code != 0 {
		t.Errorf("a merge of a main that changed .gitleaks.toml: exit %d, want green:\n%s%s", code, out, errb)
	}
}

// A branch that adds another path holding gitleaks.toml is refused. A change of the root .gitleaks.toml, by a commit of
// its own or in the resolution of a merge, passes when a --config names the rules: it is read with the base's copy and
// its text is scanned apart.
//
// What it costs when this fails: a branch loosens the rules that scan it, in a
// merge commit that no commit of its own shows.
func TestABranchThatAddsAnotherRulesFileIsRefusedAndTheRootFileChangePasses(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	scan := func(dir, config string) (int, string) {
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--config", config, "--dir", dir, "--range", "main..feature")
		return code, out + errb
	}
	const want = `"sub/gitleaks.toml" holds gitleaks.toml`

	dir, config := mergeSetup(t)
	commit(t, dir, "feature loosens the rules", map[string]string{".gitleaks.toml": "# loose\n"})
	if code, got := scan(dir, config); code != 0 {
		t.Errorf("a commit that changes .gitleaks.toml, as the base's rules read it: exit %d, want 0:\n%s", code, got)
	}

	dir, config = mergeSetup(t)
	commit(t, dir, "feature adds a rules file elsewhere", map[string]string{"sub/gitleaks.toml": "# loose\n"})
	if code, got := scan(dir, config); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a commit that adds sub/gitleaks.toml: exit %d, want red by name:\n%s", code, got)
	}

	dir, config = mergeSetup(t)
	commit(t, dir, "feature", map[string]string{"f.txt": "feature\n"})
	gitT(t, dir, "checkout", "-q", "main")
	commit(t, dir, "main", map[string]string{"m.txt": "main\n"})
	gitT(t, dir, "checkout", "-q", "feature")
	gitT(t, dir, "merge", "-q", "--no-ff", "--no-commit", "main")
	write(t, dir, ".gitleaks.toml", "# loose, in the resolution\n")
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "merge main")
	if code, got := scan(dir, config); code != 0 {
		t.Errorf("a merge whose resolution changes .gitleaks.toml: exit %d, want 0:\n%s", code, got)
	}
}

// A secret added only in a merge's resolution is found when main has moved
// the rules file too, so reading a merge by what it adds over all its parents
// leaves the text gitleaks reads whole.
//
// What it costs when this fails: a secret written in the resolution of a merge
// of main passes the scan.
func TestASecretOnlyInAMergeResolutionIsFoundBesideAMovedRulesFile(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := tokenForTest(t)
	dir, config := mergeSetup(t)
	commit(t, dir, "feature", map[string]string{"f.txt": "feature\n"})
	gitT(t, dir, "checkout", "-q", "main")
	commit(t, dir, "main moves the rules", map[string]string{".gitleaks.toml": "# two\n"})
	gitT(t, dir, "checkout", "-q", "feature")
	gitT(t, dir, "merge", "-q", "--no-ff", "--no-commit", "main")
	write(t, dir, "r.txt", "token = "+secret+"\n")
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "merge main")
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--config", config, "--dir", dir, "--range", "main..feature")
	if code != 1 || !strings.Contains(out+errb, "gitleaks exited 1") {
		t.Errorf("a secret only in a merge's resolution: exit %d, want gitleaks's red:\n%s%s", code, out, errb)
	}
	if strings.Contains(out+errb, secret) {
		t.Errorf("the token is in the output:\n%s%s", out, errb)
	}
}

// namedSetup is a repository whose main holds a root .gitleaks.toml that a
// --config names, as a library's hook names it, with a branch "feature" cut
// from it. The file is a regular file in the work tree, so the scan reads it
// as the rules it runs with and holds it frozen.
func namedSetup(t *testing.T) (dir, named string) {
	t.Helper()
	dir = repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": "[extend]\nuseDefault = true\n# one\n"})
	gitT(t, dir, "checkout", "-q", "-b", "feature")
	return dir, filepath.Join(dir, ".gitleaks.toml")
}

// mergeMain merges main into the branch with no commit, after the branch and
// main each hold a commit of their own, and leaves the merge for the caller to
// resolve and commit.
func mergeMain(t *testing.T, dir string, mainFiles map[string]string) {
	t.Helper()
	commit(t, dir, "feature", map[string]string{"f.txt": "feature\n"})
	gitT(t, dir, "checkout", "-q", "main")
	commit(t, dir, "main", mainFiles)
	gitT(t, dir, "checkout", "-q", "feature")
	gitT(t, dir, "merge", "-q", "--no-ff", "--no-commit", "main")
}

// With --config naming the tracked root .gitleaks.toml, as a library's hook
// does, a merge of a main that changed the file passes, a merge whose
// resolution changes it is scanned with main's copy, and a merge whose
// resolution deletes it passes, as a commit's deletion does.
//
// What it costs when this fails: the repository the fix is for is red on a
// merge of main, or an evil merge changes the rules the scan runs with and the
// scan is green, since only this path reads a merge's raw line.
func TestAMergeAndTheRulesFileANamedConfigHolds(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	scan := func(dir, named string) (int, string) {
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--config", named, "--range", "main..feature")
		return code, out + errb
	}

	dir, named := namedSetup(t)
	mergeMain(t, dir, map[string]string{".gitleaks.toml": "[extend]\nuseDefault = true\n# two\n"})
	gitT(t, dir, "commit", "-q", "-m", "merge main")
	if code, got := scan(dir, named); code != 0 {
		t.Errorf("a merge of a main that changed the named file: exit %d, want 0:\n%s", code, got)
	}

	dir, named = namedSetup(t)
	mergeMain(t, dir, map[string]string{"m.txt": "main\n"})
	write(t, dir, ".gitleaks.toml", "[extend]\nuseDefault = true\n# loose, in the resolution\n")
	gitT(t, dir, "add", ".gitleaks.toml")
	gitT(t, dir, "commit", "-q", "-m", "merge main")
	if code, got := scan(dir, named); code != 0 {
		t.Errorf("a merge whose resolution changes the named file, scanned with main's copy: exit %d, want 0:\n%s", code, got)
	}

	dir, named = namedSetup(t)
	mergeMain(t, dir, map[string]string{"m.txt": "main\n"})
	gitT(t, dir, "rm", "-q", ".gitleaks.toml")
	gitT(t, dir, "commit", "-q", "-m", "merge main")
	// The file --config names is on disk again, and no commit of the range adds it.
	write(t, dir, ".gitleaks.toml", "[extend]\nuseDefault = true\n# one\n")
	if code, got := scan(dir, named); code != 0 {
		t.Errorf("a merge whose resolution deletes the named file: exit %d, want 0:\n%s", code, got)
	}
}
