//go:build unix

package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A repository shared with a group (core.sharedRepository=0660, whose folders are 0770 whatever the umask) keeps the modes of what --tree writes into it: the
// folder of a new object is 0770, as the one `git add` makes in the repository itself is.
//
// What it costs when this fails: a second account of the group cannot write an object under the prefix the scan made.
func TestATreeScanKeepsTheModesOfASharedRepository(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	dir := repo(t, map[string]string{"a.txt": "one\n", "k.txt": "clean\n"})
	gitT(t, dir, "config", "core.sharedRepository", "0660")
	objects := filepath.Join(dir, ".git", "objects")
	before := objectFolders(t, objects)
	// The folder of the edited file's blob: the object the scan's own `add` writes (the trees after it are written by
	// the repository's own git). A token whose folder the repository has already is drawn again.
	var blob string
	for range 200 {
		write(t, dir, "k.txt", "token = "+token+"\n")
		blob = strings.TrimSpace(testgit.Out(t, dir, "hash-object", "k.txt"))[:2]
		if _, old := before[blob]; !old {
			break
		}
		token = "ghp_" + plant(t) + plant(t)[:12]
	}
	if _, old := before[blob]; old {
		t.Fatalf("every blob drawn has a folder already: the row has nothing to read")
	}
	if code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree"); code != 1 {
		t.Fatalf("want red, got exit %d:\n%s%s", code, out, errb)
	}
	mode, ok := objectFolders(t, objects)[blob]
	if !ok {
		t.Fatalf("the scan wrote no object folder %s: the row has nothing to read", blob)
	}
	if mode != 0o770 {
		t.Errorf("the new object folder %s is %v, and the repository's core.sharedRepository=0660 gives drwxrwx---", blob, mode)
	}
}

// objectFolders is the modes of the two-letter folders of an object folder.
func objectFolders(t *testing.T, objects string) map[string]os.FileMode {
	t.Helper()
	entries, err := os.ReadDir(objects)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]os.FileMode{}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.IsDir() && len(e.Name()) == 2 {
			out[e.Name()] = info.Mode().Perm()
		}
	}
	return out
}
