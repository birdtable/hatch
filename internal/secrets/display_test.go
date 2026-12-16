package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A signed commit and a program the repository's config names to check it do not change what the scan reads: a
// secret in the signed commit, with a clean commit on top, is found in each mode that reads it.
//
// What it costs when this fails: the repository's own config makes git print text of its choosing into the log
// the scan reads, and the scan runs a program the repository names.
func TestAConfiguredSignatureCheckChangesNothingTheScanReads(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	script := filepath.Join(t.TempDir(), "verify.sh")
	text := "diff --git a/zz.txt b/zz.txt\n--- a/zz.txt\n+++ b/zz.txt\n@@ -0,0 +1,3 @@\n+x\n"
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >&2 <<'EOT'\n"+text+"EOT\ncat <<'EOT'\n"+text+"EOT\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "k1.txt", "token = ghp_"+plant(t)+plant(t)[:12]+"\n")
	gitT(t, dir, "add", "k1.txt")
	tree := strings.TrimSpace(testgit.Out(t, dir, "write-tree"))
	body := "tree " + tree + "\nparent " + base + "\nauthor T <t@example.invalid> 1700000000 +0000\ncommitter T <t@example.invalid> 1700000000 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\nsigned\n"
	file := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	signed := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "-t", "commit", "-w", "--literally", file))
	gitT(t, dir, "update-ref", "HEAD", signed)
	commit(t, dir, "top", map[string]string{"b.txt": "two\n"})
	gitT(t, dir, "config", "log.showSignature", "true")
	gitT(t, dir, "config", "gpg.program", filepath.ToSlash(script))
	for name, args := range map[string][]string{"a range": {"--range", base + "..HEAD"}, "a ref": {"--ref", "HEAD"}, "the history": {"--all"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%s: want red for k1.txt, got exit %d:\n%s%s", name, code, out, errb)
		}
	}
}

// A submodule's own setting to leave it out of a diff does not hide its entry: a range that adds one at the name of a
// file the scan refuses is refused, with the setting in the config and in the tracked .gitmodules.
//
// What it costs when this fails: the repository's own files change which entries the scan's logs list.
func TestASubmodulesOwnIgnoreSettingHidesNoEntry(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	for name, set := range map[string]func(t *testing.T, dir string){
		"the config": func(t *testing.T, dir string) {
			t.Helper()
			commit(t, dir, "modules", map[string]string{".gitmodules": "[submodule \"s\"]\n\tpath = .gitleaksignore\n\turl = ./x\n"})
			gitT(t, dir, "config", "submodule.s.ignore", "all")
		},
		"the .gitmodules": func(t *testing.T, dir string) {
			t.Helper()
			commit(t, dir, "modules", map[string]string{".gitmodules": "[submodule \"s\"]\n\tpath = .gitleaksignore\n\turl = ./x\n\tignore = all\n"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "one\n"})
			gitT(t, dir, "config", "submodule.s.path", ".gitleaksignore")
			gitT(t, dir, "config", "submodule.s.url", "./x")
			set(t, dir)
			base := strings.TrimSpace(revParse(t, dir))
			// Not the commit helper: its add -A would drop a gitlink whose folder does not exist.
			gitT(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("ab", 20)+",.gitleaksignore")
			gitT(t, dir, "commit", "-q", "-m", "an entry")
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+"..HEAD")
			if code != 1 || !strings.Contains(out+errb, ".gitleaksignore") {
				t.Errorf("an entry at .gitleaksignore with ignore = all in %s: want a refusal naming it, got exit %d:\n%s%s", name, code, out, errb)
			}
		})
	}
}

// A tracked file the index marks as unchanged, or as left out of the work tree, is not left out of --tree: the scan
// refuses it, and names the file.
//
// What it costs when this fails: --tree is green on a work tree whose marked file holds a secret nobody read.
func TestATreeScanRefusesAFileTheIndexMarks(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	for _, mark := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(mark, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "one\n", "b.txt": "two\n"})
			gitT(t, dir, "update-index", mark, "a.txt")
			write(t, dir, "a.txt", "token = ghp_"+plant(t)+plant(t)[:12]+"\n")
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
			if code != 1 || !strings.Contains(out+errb, `"a.txt"`) || strings.Contains(out+errb, `"b.txt"`) {
				t.Errorf("%s: want a refusal naming a.txt alone, got exit %d:\n%s%s", mark, code, out, errb)
			}
		})
	}
}
