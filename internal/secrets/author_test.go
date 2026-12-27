package secrets

import (
	"strings"
	"testing"
)

// A finding is printed with its commit, rule and file, and without the author's name and address.
//
// What it costs when this fails: a refusal in a public CI log prints a person's name and address.
func TestAFindingPrintsNoAuthor(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
	write(t, dir, "key.txt", "token = "+tokenForTest(t)+"\n")
	gitT(t, dir, "add", "key.txt")
	gitT(t, dir, "-c", "user.name=Zed Quux", "-c", "user.email=zed.quux@example.invalid", "commit", "-q", "--author=Zed Quux <zed.quux@example.invalid>", "-m", "a key")
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", "HEAD~1..HEAD")
	all := out + errb
	if code != 1 || !strings.Contains(out, "Commit:") || !strings.Contains(out, "RuleID:") || !strings.Contains(out, "File:") {
		t.Fatalf("exit %d, want 1 with the commit, rule and file:\n%s", code, all)
	}
	for _, not := range []string{"Zed Quux", "zed.quux", "Author:", "Email:"} {
		if strings.Contains(all, not) {
			t.Errorf("the output holds %q:\n%s", not, all)
		}
	}
}
