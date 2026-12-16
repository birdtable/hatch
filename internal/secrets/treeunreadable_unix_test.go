//go:build unix

package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A tracked file in a folder the scan cannot enter (mode 000), edited to hold a token, makes --tree red and names the
// file: git add --update says "Permission denied" for it and exits 0, keeping the index's blob.
//
// What it costs when this fails: --tree is green on a work tree whose edited file the scan could not read.
func TestATreeScanNamesATrackedFileItCannotRead(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := "token = ghp_" + plant(t) + plant(t)[:12] + "\n"
	dir := repo(t, map[string]string{"a.txt": "one\n", "locked/k.txt": strings.Repeat("x", len(secret)-1) + "\n"})
	write(t, dir, "locked/k.txt", secret)
	locked := filepath.Join(dir, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Fatal("the folder of mode 000 can still be read, as it can by root: run the test as another account")
	}
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
	if code != 1 || !strings.Contains(out+errb, "locked/k.txt") {
		t.Errorf("want red naming locked/k.txt, got exit %d:\n%s%s", code, out, errb)
	}
}
