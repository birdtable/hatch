package secrets

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A change of the root .gitleaks.toml is red without the switch and passes with it, and the pass is scanned by the
// config the caller names: a secret the pushed rules would allow is still found.
//
// What it costs when this fails: a push brings the rule that lets its own secret through, or no repository can
// bring in a rules file at all.
func TestTheRulesFilePassesOnlyUnderTheSwitchAndScansNothing(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	base := filepath.Join(t.TempDir(), "base.toml")
	if err := os.WriteFile(base, []byte("[extend]\nuseDefault = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	allowAll := "[extend]\nuseDefault = true\n\n[[allowlists]]\npaths = ['''.*''']\n"
	scan := func(dir string, run func(context.Context, []string, *bytes.Buffer) int) (int, string) {
		var out bytes.Buffer
		code := run(context.Background(), []string{"--range", "HEAD~1..HEAD", "--gitleaks", bin, "--dir", dir, "--config", base}, &out)
		return code, out.String()
	}
	plain := func(ctx context.Context, args []string, b *bytes.Buffer) int { return Run(ctx, args, b, b) }
	allowing := func(ctx context.Context, args []string, b *bytes.Buffer) int {
		return RunAllowingRules(ctx, args, b, b)
	}

	clean := repo(t, map[string]string{"a.txt": "nothing here\n"})
	commit(t, clean, "rules", map[string]string{".gitleaks.toml": allowAll})
	if code, got := scan(clean, plain); code != 1 || !strings.Contains(got, "holds gitleaks.toml") {
		t.Errorf("a rules change without the switch: exit %d, want 1 for its path:\n%s", code, got)
	}
	if code, got := scan(clean, allowing); code != 0 {
		t.Errorf("a rules change under the switch: exit %d, want 0:\n%s", code, got)
	}

	leaky := repo(t, map[string]string{"a.txt": "nothing here\n"})
	commit(t, leaky, "rules and a token", map[string]string{".gitleaks.toml": allowAll, "b.txt": "token = " + tokenForTest(t) + "\n"})
	if code, got := scan(leaky, allowing); code != 1 || !strings.Contains(got, "it found a secret") {
		t.Errorf("a secret the pushed rules allow: exit %d, want 1 for the finding:\n%s", code, got)
	}
}

// The switch passes one path, added or changed as a regular file. A deletion, another path that holds
// gitleaks.toml, and a .gitleaksignore stay red.
//
// What it costs when this fails: the switch for a rules change also passes a file nobody was asked to read.
func TestTheSwitchPassesOnlyTheRootRulesFile(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		files  map[string]string
		remove string
		want   string
	}{
		"deleted":          {remove: ".gitleaks.toml", want: "is deleted, or left as no regular file"},
		"in a folder":      {files: map[string]string{"sub/.gitleaks.toml": "x\n"}, want: "holds gitleaks.toml"},
		"another name":     {files: map[string]string{"my-gitleaks.toml": "x\n"}, want: "holds gitleaks.toml"},
		"beside an ignore": {files: map[string]string{".gitleaks.toml": "y\n", ".gitleaksignore": "x\n"}, want: ".gitleaksignore"},
	} {
		dir := repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": "x\n"})
		if c.remove != "" {
			gitT(t, dir, "rm", "-q", c.remove)
		}
		commit(t, dir, name, c.files)
		// A .gitleaksignore is refused in the root before any commit is read: take it off the disk, so the row
		// reads the commit.
		if _, ok := c.files[".gitleaksignore"]; ok {
			if err := os.Remove(filepath.Join(dir, ".gitleaksignore")); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		code := RunAllowingRules(context.Background(), []string{"--range", "HEAD~1..HEAD", "--gitleaks", "none-here", "--dir", dir, "--config", "none.toml"}, &out, &out)
		if code != 1 || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: exit %d, want 1 naming %q:\n%s", name, code, c.want, out.String())
		}
	}
}

// A clone whose own config prints a signature check hides no path from the rules-file read: git writes the
// verifier's lines before a signed commit's first record, and the scan asks for no signature, so each record is
// read as it is. Here a signed commit deletes the root .gitleaks.toml behind a first path that would be read as the
// record's, and it stays red.
//
// What it costs when this fails: under the switch, a deleted or linked rules file gets by in a clone that shows
// signatures, and the push is scanned by rules nobody read.
func TestASignatureCheckInTheCloneHidesNoPathFromTheRulesRead(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": "x\n"})
	verifier := filepath.Join(t.TempDir(), "verify")
	script := "#!/bin/sh\necho '[GNUPG:] GOODSIG 0 stand-in'\necho 'gpg: Good signature from stand-in' >&2\n"
	if err := os.WriteFile(verifier, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "config", "log.showSignature", "true")
	gitT(t, dir, "config", "gpg.program", filepath.ToSlash(verifier))
	// The commit is built with no index and no file: its tree is written as bytes, because a colon is no name a
	// Windows file can have, and Git for Windows refuses it in an index whatever core.protectNTFS says. The tree
	// holds the crafted name, which sorts first, and a.txt, and no .gitleaks.toml, so the commit deletes it.
	blob := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(blob, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oid := func(hexID string) []byte {
		b, err := hex.DecodeString(strings.TrimSpace(hexID))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var tree bytes.Buffer
	tree.WriteString("100644  :a b c d e\x00")
	tree.Write(oid(gitOut(t, dir, "hash-object", "-w", blob)))
	tree.WriteString("100644 a.txt\x00")
	tree.Write(oid(gitOut(t, dir, "rev-parse", "HEAD:a.txt")))
	treeFile := filepath.Join(t.TempDir(), "tree")
	if err := os.WriteFile(treeFile, tree.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	treeID := strings.TrimSpace(gitOut(t, dir, "hash-object", "-t", "tree", "--literally", "-w", treeFile))
	made := strings.TrimSpace(gitOut(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit-tree", "-p", "HEAD", "-m", "deletes the rules behind a name that sorts first", treeID))
	gitT(t, dir, "reset", "-q", "--soft", made)
	raw := gitOut(t, dir, "cat-file", "commit", "HEAD")
	head, body, _ := strings.Cut(raw, "\n\n")
	signed := head + "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n stand-in\n -----END PGP SIGNATURE-----\n\n" + body
	obj := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(obj, []byte(signed), 0o600); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "reset", "-q", "--soft", strings.TrimSpace(gitOut(t, dir, "hash-object", "-t", "commit", "-w", obj)))
	var out bytes.Buffer
	code := RunAllowingRules(context.Background(), []string{"--range", "HEAD~1..HEAD", "--gitleaks", "none-here", "--dir", dir, "--config", "none.toml"}, &out, &out)
	if code != 1 || !strings.Contains(out.String(), "is deleted, or left as no regular file") {
		t.Errorf("a deleted rules file behind a signature check: exit %d, want 1 naming the deletion:\n%s", code, out.String())
	}
}
