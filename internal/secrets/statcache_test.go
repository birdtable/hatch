package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/testgit"
)

// A tracked file edited in place to the same size, with its modification time put back, is read by --tree as it is on
// disk, whatever the repository's own settings say of how git tells a file changed (core.trustctime=false and
// core.checkStat=minimal leave it with the size and the modification time alone). The index was written after the
// file's time, so git does not take the entry as racy.
//
// What it costs when this fails: --tree is green on a work tree whose edited file holds a secret that git's stat
// cache took for the committed text.
func TestATreeScanReadsAFileEditedToTheSameSizeWithItsTimePutBack(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := "token = ghp_" + plant(t) + plant(t)[:12] + "\n"
	for name, set := range map[string][][2]string{
		"the ctime untrusted":  {{"core.trustctime", "false"}},
		"a minimal stat check": {{"core.checkStat", "minimal"}},
		"both":                 {{"core.trustctime", "false"}, {"core.checkStat", "minimal"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "one\n"})
			for _, kv := range set {
				gitT(t, dir, "config", kv[0], kv[1])
			}
			file := filepath.Join(dir, "k.txt")
			past := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
			write(t, dir, "k.txt", strings.Repeat("x", len(secret)-1)+"\n")
			if err := os.Chtimes(file, past, past); err != nil {
				t.Fatal(err)
			}
			gitT(t, dir, "add", "k.txt")
			gitT(t, dir, "commit", "-q", "-m", "k")
			gitT(t, dir, "update-index", "--refresh")
			// Git's stat has the second only: a change in the same second as the entry's own is one it cannot tell.
			// The second is the file system's own, read from a file it stamps: its clock runs behind the process's
			// (a coarse tick on Linux and Windows), so the process's next second is not yet the file's.
			for start := fsSecond(t, dir); fsSecond(t, dir) == start; {
				runtime.Gosched()
			}
			write(t, dir, "k.txt", secret)
			if err := os.Chtimes(file, past, past); err != nil {
				t.Fatal(err)
			}
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
			if code != 1 || !strings.Contains(out+errb, "k.txt") {
				t.Errorf("want red for k.txt, got exit %d:\n%s%s", code, out, errb)
			}
		})
	}
}

// A tracked file outside a sparse checkout's patterns, present on disk with a token the commit does not hold, is read
// by --tree: the repository's sparse settings leave no file out of the snapshot, whether the checkout is a cone one or
// its patterns were written by hand.
//
// What it costs when this fails: --tree is green on a work tree whose out-of-pattern file holds a secret.
func TestATreeScanReadsATrackedFileOutsideASparseCheckout(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := "token = ghp_" + plant(t) + plant(t)[:12] + "\n"
	for name, setup := range map[string]func(t *testing.T, dir string){
		"a cone checkout": func(t *testing.T, dir string) {
			t.Helper()
			gitT(t, dir, "sparse-checkout", "set", "--cone", "keep")
		},
		"patterns written by hand": func(t *testing.T, dir string) {
			t.Helper()
			gitT(t, dir, "config", "core.sparseCheckout", "true")
			if err := os.WriteFile(filepath.Join(dir, ".git", "info", "sparse-checkout"), []byte("/keep/\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitT(t, dir, "read-tree", "-mu", "HEAD")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"keep/a.txt": "one\n", "other/k.txt": strings.Repeat("x", len(secret)-1) + "\n"})
			setup(t, dir)
			if err := os.MkdirAll(filepath.Join(dir, "other"), 0o700); err != nil {
				t.Fatal(err)
			}
			write(t, dir, "other/k.txt", secret)
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
			if code != 1 || !strings.Contains(out+errb, "k.txt") {
				t.Errorf("want red for k.txt, got exit %d:\n%s%s", code, out, errb)
			}
		})
	}
}

// fsSecond is the second the file system of dir stamps on a file written now: a probe file in the git directory,
// which no scan reads.
func fsSecond(t *testing.T, dir string) int64 {
	t.Helper()
	probe := filepath.Join(dir, ".git", "probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime().Unix()
}

// --tree leaves the caller's index as it was: the scan of a file that differs from the index stages nothing and
// the index file is the same bytes after the run.
//
// What it costs when this fails: a scan stages what it read, and the caller's next commit carries it.
func TestATreeScanLeavesTheCallersIndexAlone(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	write(t, dir, "a.txt", "two\n")
	before := testgit.Out(t, dir, "diff", "--cached", "--name-only")
	code, _, errb := runSecrets(t, "--gitleaks", self(t), "--config", config(t, "under"), "--dir", dir, "--tree")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, errb)
	}
	if after := testgit.Out(t, dir, "diff", "--cached", "--name-only"); after != before {
		t.Errorf("the staged names were %q, and are %q after a --tree scan", before, after)
	}
}

// A tracked file whose text git would convert on the way in (the ident attribute, or a working-tree-encoding) is read
// by --tree as the bytes on disk, whichever file names the attribute: the repository's info/attributes, or the file its
// config names as core.attributesFile. The empty attribute source holds back the committed tree's attributes only.
//
// What it costs when this fails: --tree is green on a work tree whose file holds a token inside text git rewrites
// (`$Id: <token> $` is recorded as `$Id$`).
func TestATreeScanReadsAFileWhateverAnAttributeOfTheRepositoryConverts(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	token := "ghp_" + plant(t) + plant(t)[:12]
	for name, c := range map[string]struct{ attr, body string }{
		"ident":                 {"k.txt ident\n", "$Id: " + token + " $\n"},
		"working-tree-encoding": {"k.txt working-tree-encoding=UTF-16BE\n", "token = " + token + "\n"},
	} {
		for where, place := range map[string]func(t *testing.T, dir, attr string){
			"info attributes": func(t *testing.T, dir, attr string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte(attr), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			"core.attributesFile": func(t *testing.T, dir, attr string) {
				t.Helper()
				file := filepath.Join(t.TempDir(), "attributes")
				if err := os.WriteFile(file, []byte(attr), 0o600); err != nil {
					t.Fatal(err)
				}
				gitT(t, dir, "config", "core.attributesFile", file)
			},
		} {
			t.Run(name+" in "+where, func(t *testing.T) {
				t.Parallel()
				dir := repo(t, map[string]string{"a.txt": "one\n", "k.txt": "clean\n"})
				place(t, dir, c.attr)
				write(t, dir, "k.txt", c.body)
				code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
				if code != 1 || !strings.Contains(out+errb, "k.txt") {
					t.Errorf("want red for k.txt, got exit %d:\n%s%s", code, out, errb)
				}
			})
		}
	}
}

// A tracked file at a path past 260 characters, edited to hold a token, is read by --tree on every system: on Windows
// git needs core.longpaths for it, and without it passes the file over.
//
// What it costs when this fails: --tree is green on a work tree whose long-path file holds a secret.
func TestATreeScanReadsATrackedFileAtAPathPastMaxPath(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := "token = ghp_" + plant(t) + plant(t)[:12] + "\n"
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	folder := strings.Repeat("g", 100)
	rel := folder + "/" + folder + "/" + folder + "/k.txt" // 300 characters of the path under the work tree alone
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, rel, strings.Repeat("x", len(secret)-1)+"\n")
	gitT(t, dir, "-c", "core.longpaths=true", "add", "--", rel)
	gitT(t, dir, "-c", "core.longpaths=true", "commit", "-q", "-m", "long")
	write(t, dir, rel, secret)
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
	if code != 1 || !strings.Contains(out+errb, "github-pat") {
		t.Errorf("want red with a finding for the long path, got exit %d:\n%s%s", code, out, errb)
	}
}
