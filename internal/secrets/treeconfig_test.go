package secrets

import (
	"strings"
	"testing"
)

// A repository that splits its index (core.splitIndex=true) is scanned by --tree: the copy of the index is one file,
// so no shared index of the repository's has to be found beside it.
//
// What it costs when this fails: --tree is red on every run of such a repository, "git add --update exited 128".
func TestATreeScanReadsAFileOfARepositoryThatSplitsItsIndex(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	dir := repo(t, map[string]string{"a.txt": "one\n", "k.txt": "clean\n"})
	gitT(t, dir, "config", "core.splitIndex", "true")
	gitT(t, dir, "update-index", "--split-index")
	write(t, dir, "k.txt", "token = "+token+"\n")
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
	if code != 1 || !strings.Contains(out+errb, "k.txt") || strings.Contains(out+errb, "exited 128") {
		t.Errorf("want red for k.txt, got exit %d:\n%s%s", code, out, errb)
	}
}
