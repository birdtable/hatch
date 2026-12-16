package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// signedRepo is a repository whose second commit carries a signature header and holds a secret, with a clean commit on
// top.
func signedRepo(t *testing.T) string {
	t.Helper()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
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
	return dir
}

// Each setting that names a program git can run is given one that leaves a marker file: the scan runs none of them,
// finds the secret, and leaves no marker. A row whose program git would not run on a log anyway is a control.
//
// What it costs when this fails: a program the repository names runs on the machine of whoever scans it.
func TestNoProgramTheRepositoryNamesRunsInTheScan(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	rows := map[string][][2]string{
		"gpg.program":         {{"log.showSignature", "true"}, {"gpg.program", "@"}},
		"gpg.openpgp.program": {{"log.showSignature", "true"}, {"gpg.openpgp.program", "@"}},
		"gpg.ssh.program":     {{"log.showSignature", "true"}, {"gpg.format", "ssh"}, {"gpg.ssh.program", "@"}},
		"gpg.x509.program":    {{"log.showSignature", "true"}, {"gpg.format", "x509"}, {"gpg.x509.program", "@"}},
		"core.fsmonitor":      {{"core.fsmonitor", "@"}},
		"core.hooksPath":      {{"core.hooksPath", "#"}},
		"core.pager":          {{"core.pager", "@"}, {"pager.log", "@"}},
		"core.sshCommand":     {{"core.sshCommand", "@"}},
		"credential.helper":   {{"credential.helper", "@"}},
		"diff.external":       {{"diff.external", "@"}},
		"textconv":            {{"diff.hide.textconv", "@"}, {"diff.hide.command", "@"}},
		"filter":              {{"filter.hide.clean", "@"}, {"filter.hide.smudge", "@"}, {"filter.hide.process", "@"}},
		"include":             {{"include.path", "%"}},
	}
	for name, keys := range rows {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := signedRepo(t)
			marker := filepath.ToSlash(filepath.Join(t.TempDir(), "marker"))
			prog := filepath.ToSlash(filepath.Join(t.TempDir(), "prog.sh"))
			body := "#!/bin/sh\necho ran > '" + marker + "'\ncat >/dev/null 2>&1\nexit 0\n"
			if err := os.WriteFile(prog, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
			hooks := t.TempDir()
			for _, h := range []string{"reference-transaction", "post-index-change", "pre-auto-gc"} {
				if err := os.WriteFile(filepath.Join(hooks, h), []byte(body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			included := filepath.ToSlash(filepath.Join(t.TempDir(), "included"))
			if err := os.WriteFile(included, []byte("[log]\n\tshowSignature = true\n[gpg]\n\tprogram = "+prog+"\n[core]\n\tfsmonitor = "+prog+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, kv := range keys {
				v := strings.NewReplacer("@", prog, "#", filepath.ToSlash(hooks), "%", included).Replace(kv[1])
				gitT(t, dir, "config", "--add", kv[0], v)
			}
			write(t, filepath.Join(dir, ".git", "info"), "attributes", "* diff=hide filter=hide\n")
			for _, mode := range [][]string{{"--ref", "HEAD"}, {"--all"}, {"--tree"}} {
				code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, mode...)...)
				if name == "filter" && mode[0] == "--tree" {
					// The snapshot refuses the configuration that defines a filter, which runs nothing.
					if code != 1 || !strings.Contains(errb+out, "a filter program") {
						t.Errorf("%s %v: want the refusal, got exit %d:\n%s%s", name, mode, code, out, errb)
					}
				} else if code != 1 || !strings.Contains(out+errb, "k1.txt") {
					t.Errorf("%s %v: want red for k1.txt, got exit %d:\n%s%s", name, mode, code, out, errb)
				}
				if _, err := os.Stat(marker); err == nil {
					t.Errorf("%s %v: a program the repository names ran", name, mode)
					_ = os.Remove(marker)
				}
			}
		})
	}
}
