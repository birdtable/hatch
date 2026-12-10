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

// A branch that changes .gitleaks.toml itself is refused, by a commit of its
// own and in the resolution of a merge, where the merge's file differs from
// both parents'.
//
// What it costs when this fails: a branch loosens the rules that scan it, in a
// merge commit that no commit of its own shows.
func TestABranchThatChangesTheRulesFileIsRefusedByCommitAndInAMerge(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	scan := func(dir, config string) (int, string) {
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--config", config, "--dir", dir, "--range", "main..feature")
		return code, out + errb
	}
	const want = `".gitleaks.toml" holds gitleaks.toml`

	dir, config := mergeSetup(t)
	commit(t, dir, "feature loosens the rules", map[string]string{".gitleaks.toml": "# loose\n"})
	if code, got := scan(dir, config); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a commit that changes .gitleaks.toml: exit %d, want red by name:\n%s", code, got)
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
	if code, got := scan(dir, config); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a merge whose resolution changes .gitleaks.toml: exit %d, want red by name:\n%s", code, got)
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
