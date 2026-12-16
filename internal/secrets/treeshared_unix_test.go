//go:build unix

package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A repository shared with a group keeps the modes of what --tree writes into it: the folder of a new object is
// group-writable, as the one `git add` made in the repository itself makes it.
//
// The scan's `add` makes a folder only where its blob is not one the snapshot has written already, and the snapshot
// writes each file as the repository's attributes clean it: k.txt is committed `text eol=lf`, and the file on disk is
// CRLF, so the snapshot's blob is the LF one and the scan's (read with no attributes) is the CRLF one, in a folder of
// its own.
//
// What it costs when this fails: a second account of the group cannot write an object under the prefix the scan made.
func TestATreeScanKeepsTheModesOfASharedRepository(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		share func(*testing.T, string)
	}{
		{"group", func(t *testing.T, dir string) { t.Helper(); gitT(t, dir, "config", "core.sharedRepository", "group") }},
		{"0660", func(t *testing.T, dir string) { t.Helper(); gitT(t, dir, "config", "core.sharedRepository", "0660") }},
		// A line of the config with a key and no value, which git reads as true, and true is group. Only a hand edit
		// writes it, so the row writes it by hand.
		{"a bare key", func(t *testing.T, dir string) {
			t.Helper()
			f, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString("[core]\n\tsharedRepository\n"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bin := realGitleaks(t)
			dir := repo(t, map[string]string{".gitattributes": "k.txt text eol=lf\n", "a.txt": "one\n", "k.txt": "clean\n"})
			tc.share(t, dir)
			objects := filepath.Join(dir, ".git", "objects")
			before := objectFolders(t, objects)
			// The folder of the CRLF file's raw blob: the object the scan's own `add` writes. A token whose folder
			// the repository has already (or the snapshot's blob will make) is drawn again.
			var blob string
			for range 200 {
				token := "ghp_" + plant(t) + plant(t)[:12]
				write(t, dir, "k.txt", "token = "+token+"\r\n")
				blob = strings.TrimSpace(testgit.Out(t, dir, "hash-object", "--no-filters", "k.txt"))[:2]
				filtered := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "k.txt"))[:2]
				if _, old := before[blob]; !old && blob != filtered {
					break
				}
				blob = ""
			}
			if blob == "" {
				t.Fatalf("every blob drawn has a folder already: the row has nothing to read")
			}
			if code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree"); code != 1 {
				t.Fatalf("want red, got exit %d:\n%s%s", code, out, errb)
			}
			mode, ok := objectFolders(t, objects)[blob]
			if !ok {
				t.Fatalf("the scan wrote no object folder %s: the row has nothing to read", blob)
			}
			if mode&0o070 != 0o070 {
				t.Errorf("the new object folder %s is %v, and a repository shared with its group gives group-writable", blob, mode)
			}
		})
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
