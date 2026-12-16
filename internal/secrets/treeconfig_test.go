package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/testgit"
)

// caseSensitiveRepo is a repository on a case-sensitive volume with files in one commit (HATCH_CASE_SENSITIVE_DIR
// names a folder of one where the temp folder is not). Where none can be made the row says so: it fails on Linux,
// whose volumes are case-sensitive, and is skipped elsewhere.
func caseSensitiveRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	base := os.Getenv("HATCH_CASE_SENSITIVE_DIR")
	if base == "" {
		base = t.TempDir()
	}
	dir, err := os.MkdirTemp(base, "cs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "PROBE")); err == nil {
		if runtime.GOOS == "linux" {
			t.Fatal("this row needs a case-sensitive volume, and the folder it was given is not one")
		}
		t.Skip("this row needs a case-sensitive volume: set HATCH_CASE_SENSITIVE_DIR to a folder on one")
	}
	gittest.Init(t, dir, "-b", "main")
	for name, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, dir, name, body)
	}
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "c")
	return dir
}

// Two tracked names one case apart (K.txt beside k.txt, d/x.txt beside D/x.txt) are two files to --tree, whatever
// core.ignoreCase says: the edit of the one that sorts first is read, and a pair of folders is scanned and not
// refused. The rows set the key both ways in the repository, which every git of the scan must leave unread, as it
// must the probe of the scan's own folder (a repository on a case-sensitive volume, its temp folder on a
// case-insensitive one, is the case this stands for).
//
// What it costs when this fails: --tree is green on a token in K.txt, or refuses a repository with two folders one
// case apart, where the drain scans.
func TestATreeScanTellsTwoNamesOneCaseApartWhateverIgnoreCaseSays(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	for name, c := range map[string]struct {
		files map[string]string
		edit  string
	}{
		"a file":   {map[string]string{"K.txt": "one\n", "k.txt": "two\n"}, "K.txt"},
		"a folder": {map[string]string{"d/x.txt": "one\n", "D/x.txt": "two\n"}, "d/x.txt"},
	} {
		for _, ic := range []string{"true", "false"} {
			t.Run(name+" ignoreCase "+ic, func(t *testing.T) {
				t.Parallel()
				dir := caseSensitiveRepo(t, c.files)
				gitT(t, dir, "config", "core.ignoreCase", ic)
				write(t, dir, c.edit, "token = "+token+"\n")
				code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
				if code != 1 || !strings.Contains(out+errb, filepath.Base(c.edit)) {
					t.Errorf("want red for %s, got exit %d:\n%s%s", c.edit, code, out, errb)
				}
			})
		}
	}
}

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

// A repository shared with a group (core.sharedRepository=0660, whose folders are 0770 whatever the umask) keeps the modes of what --tree writes into it: the
// folder of a new object is 0770, as the one `git add` makes in the repository itself is.
//
// What it costs when this fails: a second account of the group cannot write an object under the prefix the scan made.
func TestATreeScanKeepsTheModesOfASharedRepository(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the modes of a folder are not Windows's")
	}
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	dir := repo(t, map[string]string{"a.txt": "one\n", "k.txt": "clean\n"})
	gitT(t, dir, "config", "core.sharedRepository", "0660")
	objects := filepath.Join(dir, ".git", "objects")
	before := objectFolders(t, objects)
	write(t, dir, "k.txt", "token = "+token+"\n")
	// The folder of the edited file's blob: the object the scan's own `add` writes (the trees after it are written
	// by the repository's own git).
	blob := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "k.txt"))[:2]
	if _, old := before[blob]; old {
		t.Fatalf("the repository has the object folder %s already: the row has nothing to read", blob)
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

// With core.longpaths=true a tracked file past MAX_PATH is read by --tree, as git in the repository reads it.
//
// What it costs when this fails: the edit is not recorded (the add keeps the index's blob) and --tree is green on a
// token in it. A Windows row: elsewhere there is no such limit.
func TestATreeScanReadsAFilePastMaxPathWhereTheRepositoryAllowsLongPaths(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("MAX_PATH is Windows's")
	}
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	long := filepath.Join(strings.Repeat("d", 100), strings.Repeat("e", 100), strings.Repeat("f", 100), "k.txt")
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	gitT(t, dir, "config", "core.longpaths", "true")
	root := `\\?\` + dir
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(long)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, long), []byte("clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "add", "-A")
	gitT(t, dir, "commit", "-q", "-m", "long")
	if err := os.WriteFile(filepath.Join(root, long), []byte("token = "+token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
	if code != 1 || !strings.Contains(out+errb, "k.txt") {
		t.Errorf("want red for k.txt, got exit %d:\n%s%s", code, out, errb)
	}
}
