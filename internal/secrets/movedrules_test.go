package secrets

import (
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A path holding gitleaks.toml that the scope only deletes, or renames away,
// passes; one the scope adds or changes is refused as before, and so is one a
// commit of the scope deletes and a later commit adds back.
//
// What it costs when this fails: a repository whose rules file sits at a path
// the scan refuses can never move it, because the move deletes the old path
// and the scan refuses the deletion.
func TestAPathHoldingGitleaksTomlThatIsOnlyDeletedPasses(t *testing.T) {
	t.Parallel()
	const path = "gate/gitleaks.toml"
	const want = `"gate/gitleaks.toml" holds gitleaks.toml`
	setup := func() (string, string) {
		dir := repo(t, map[string]string{"a.txt": "one\n", path: "# rules\n"})
		return dir, strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	}
	scan := func(dir, base string, extra ...string) (int, string) {
		args := append([]string{"--gitleaks", self(t), "--dir", dir, "--range", base + "..HEAD"}, extra...)
		code, out, errb := runSecrets(t, args...)
		return code, out + errb
	}
	// A range that only deletes or renames adds no text, so git counts no commit
	// and the stand-in must say it scanned none, as gitleaks does.
	none := func() string { return config(t, "none") }

	dir, base := setup()
	gitT(t, dir, "rm", "-q", path)
	gitT(t, dir, "commit", "-q", "-m", "delete")
	if code, got := scan(dir, base, "--config", none()); code != 0 {
		t.Errorf("a deleted %s: exit %d, want green:\n%s", path, code, got)
	}

	dir, base = setup()
	gitT(t, dir, "mv", path, "gate/rules.toml")
	gitT(t, dir, "commit", "-q", "-m", "rename away")
	if code, got := scan(dir, base, "--config", none()); code != 0 {
		t.Errorf("a %s renamed away: exit %d, want green:\n%s", path, code, got)
	}

	dir, base = setup()
	commit(t, dir, "change", map[string]string{path: "# loose\n"})
	if code, got := scan(dir, base); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a changed %s: exit %d, want red by name:\n%s", path, code, got)
	}

	dir = repo(t, map[string]string{"a.txt": "one\n"})
	base = strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	commit(t, dir, "add", map[string]string{path: "# rules\n"})
	if code, got := scan(dir, base); code != 1 || !strings.Contains(got, want) {
		t.Errorf("an added %s: exit %d, want red by name:\n%s", path, code, got)
	}

	dir, base = setup()
	gitT(t, dir, "rm", "-q", path)
	gitT(t, dir, "commit", "-q", "-m", "delete")
	commit(t, dir, "add back", map[string]string{path: "# loose\n"})
	if code, got := scan(dir, base); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a %s deleted and added back: exit %d, want red by name:\n%s", path, code, got)
	}

	// Added with content and deleted later in the same range: the adding
	// commit's patch is what gitleaks skips, so the range stays red.
	dir = repo(t, map[string]string{"a.txt": "one\n"})
	base = strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	commit(t, dir, "add with content", map[string]string{path: "token = \"planted\"\n"})
	gitT(t, dir, "rm", "-q", path)
	gitT(t, dir, "commit", "-q", "-m", "delete later")
	if code, got := scan(dir, base); code != 1 || !strings.Contains(got, want) {
		t.Errorf("a %s added with content and deleted later in the range: exit %d, want red by name:\n%s", path, code, got)
	}
}
