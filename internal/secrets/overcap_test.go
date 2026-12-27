package secrets

import (
	"encoding/hex"
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// A file over the cap is named as skipped, with its size, and the run is red for it; a file under it is still
// scanned.
//
// What it costs when this fails: gitleaks skips a large file in a history scan with a debug line and exits 0, so a
// secret written into one passes unread and unnamed, or a file under the cap goes unread.
func TestAFileOverTheCapIsNamedAndOneUnderItIsScanned(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := "ghp_" + plant(t) + plant(t)[:12]
	line := "token = " + secret + "\n"
	pad := func(n int) string { return strings.Repeat("x", n) + "\n" }
	over := line + pad(2_500_000)  // 2.5 MB: gitleaks at a cap of 1 skips a file of 2 MB or more
	under := line + pad(1_500_000) // 1.5 MB: read at a cap of 1
	dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "big", map[string]string{"big.txt": over})
	rng := base + "..HEAD"

	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", rng, "--max-target-megabytes", "1")
	want := "skipped, not read by gitleaks: \"big.txt\", " + itoa(len(over)) + " bytes, over the cap of 1 MB"
	const red = "red: 1 files over the cap of 1 MB went unread"
	if code != 1 || !strings.Contains(out, want) || !strings.Contains(out, "1 files over the cap went unread") || !strings.Contains(errb, red) || strings.Contains(out, "green") {
		t.Errorf("a secret in a file over the cap: want red with the file named and its size, got exit %d:\n%s%s", code, out, errb)
	}
	// The default cap, with no flag: a clean file of 11 MB is unread, so red.
	plain := repo(t, map[string]string{"a.txt": "nothing here\n"})
	commit(t, plain, "eleven", map[string]string{"eleven.txt": pad(11_000_000)})
	if code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", plain, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(errb, "over the cap of 10 MB went unread") {
		t.Errorf("a file over the default cap: want red, got exit %d:\n%s%s", code, out, errb)
	}
	if code, out, errb = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", rng, "--max-target-megabytes", "0"); code != 1 || strings.Contains(out, "skipped") || strings.Contains(out+errb, secret) {
		t.Errorf("no cap: want red, nothing skipped and no value printed, got exit %d:\n%s%s", code, out, errb)
	}
	if code, out, errb = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", rng, "--max-target-megabytes", "3"); code != 1 || strings.Contains(out, "skipped") {
		t.Errorf("a cap above the file: want red, nothing skipped, got exit %d:\n%s%s", code, out, errb)
	}

	commit(t, dir, "mid", map[string]string{"mid.txt": under})
	code, out, errb = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", "HEAD~1..HEAD", "--max-target-megabytes", "1")
	if code != 1 || strings.Contains(out, "skipped") || strings.Contains(out+errb, secret) {
		t.Errorf("a planted secret in a file under the cap: want red, not named as skipped, got exit %d:\n%s%s", code, out, errb)
	}
	// The work tree is read as one root commit, and the same two files are held to the same cap.
	code, out, errb = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree", "--max-target-megabytes", "1")
	if code != 1 || !strings.Contains(out, "skipped, not read by gitleaks: \"big.txt\", "+itoa(len(over))+" bytes") || strings.Contains(out, "gitleaks: \"mid.txt\"") {
		t.Errorf("--tree: want red for the file under the cap, and only big.txt named, got exit %d:\n%s%s", code, out, errb)
	}
	if DefaultMaxTargetMegabytes != 10 {
		t.Errorf("the default cap is %d MB, and the usage says 10", DefaultMaxTargetMegabytes)
	}
	if code, out, _ = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", rng, "--max-target-megabytes", "-1"); code != exitUsage {
		t.Errorf("a negative cap: want a usage error, got exit %d:\n%s", code, out)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// A copy of an over-cap blob under a new name, and a file restored after a change, are named as skipped in a range
// and in a staged change, though the base's tree already holds the blob (finding 1 of 7764792618).
//
// What it costs when this fails: git's list of new objects leaves out a blob the base holds, but gitleaks still skips
// the whole added file for its size, so a secret written there passes unread, unnamed and green.
func TestACopyOrARestoreOfAnOverCapBlobIsNamed(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	over := "token = ghp_" + plant(t) + plant(t)[:12] + "\n" + strings.Repeat("x", 2_500_000) + "\n"
	check := func(what string, code int, out, errb, name string) {
		t.Helper()
		want := "skipped, not read by gitleaks: " + strconv.Quote(name) + ", " + itoa(len(over)) + " bytes, over the cap of 1 MB"
		if code != 1 || !strings.Contains(out, want) || !strings.Contains(errb, "files over the cap of 1 MB went unread") {
			t.Errorf("%s: want red with %s named and its size, got exit %d:\n%s%s", what, name, code, out, errb)
		}
	}

	dir := repo(t, map[string]string{"big.txt": over})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "copy", map[string]string{"copy.txt": over})
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+"..HEAD", "--max-target-megabytes", "1")
	check("a range that copies the base's file", code, out, errb, "copy.txt")

	commit(t, dir, "shrink", map[string]string{"big.txt": "small\n"})
	commit(t, dir, "restore", map[string]string{"big.txt": over})
	code, out, errb = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", "HEAD~2..HEAD", "--max-target-megabytes", "1")
	check("a range that shrinks a file and restores it", code, out, errb, "big.txt")

	write(t, dir, "staged.txt", over)
	gitT(t, dir, "add", "staged.txt")
	code, out, errb = runSecrets(t, "--gitleaks", bin, "--dir", dir, "--staged", "--max-target-megabytes", "1")
	check("a staged copy of HEAD's file", code, out, errb, "staged.txt")
}

// A submodule added in a range is no file of this repository: its commit id is no object here, so the cap's list
// passes it by, and the run is not refused for it.
//
// What it costs when this fails: a range or staged change that adds or moves a submodule is red at any cap above 0,
// for a reason that has nothing to do with the cap.
func TestASubmoduleInARangeIsNotSizedAtACap(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	over := "nothing\n" + strings.Repeat("x", 2_500_000) + "\n"
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	// Not the commit helper: its add -A would drop a gitlink whose folder does not exist.
	write(t, dir, "big.txt", over)
	gitT(t, dir, "add", "big.txt")
	gitT(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("ab", 20)+",sub") // a commit of the submodule's own repository: no object here
	gitT(t, dir, "commit", "-q", "-m", "submodule and a big file")
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+"..HEAD", "--max-target-megabytes", "1")
	if code != 1 || !strings.Contains(out, "skipped, not read by gitleaks: \"big.txt\", ") || strings.Contains(out, "\"sub\"") || !strings.Contains(out, "1 files over the cap went unread") {
		t.Errorf("a range that adds a submodule and a big file: want red with only big.txt named, got exit %d:\n%s%s", code, out, errb)
	}
}

// A repository's own log.showRoot=false does not hide a root commit: its secret under the cap is found, and its
// file over the cap is named, in --ref and in --tree (finding 1 of 7766714764).
//
// What it costs when this fails: git prints no diff for a root commit, so gitleaks, the commit count and the cap's
// list all see nothing, and a root commit's secret passes green with its big file unnamed.
func TestARootCommitIsReadWhateverTheRepositorysShowRoot(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	small := "token = ghp_" + plant(t) + plant(t)[:12] + "\n"
	big := "token = ghp_" + plant(t) + plant(t)[:12] + "\n" + strings.Repeat("x", 2_500_000) + "\n"
	dir := repo(t, map[string]string{"small.txt": small, "big.txt": big})
	gitT(t, dir, "config", "log.showRoot", "false")
	for _, mode := range [][]string{{"--ref", "HEAD"}, {"--tree"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir, "--max-target-megabytes", "1"}, mode...)...)
		if code != 1 || !strings.Contains(out+errb, "small.txt") || !strings.Contains(out, "skipped, not read by gitleaks: \"big.txt\", "+itoa(len(big))+" bytes") {
			t.Errorf("%v with log.showRoot=false: want red for small.txt with big.txt named, got exit %d:\n%s%s", mode, code, out, errb)
		}
	}
}

// The cap's list names each path as git gives it: a path that ends in a line break is not another file's name
// (finding 2 of 7766714764). The paths are put in the index and not on disk, so every system can hold them.
//
// What it costs when this fails: a skip is named for the file `tail` when it was `tail` and a line break that went
// unread, so the person looks at the wrong file.
func TestAPathThatEndsInALineBreakIsNamedAsItIs(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	over := "nothing\n" + strings.Repeat("x", 2_500_000) + "\n"
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	write(t, dir, "blob-over", over)
	write(t, dir, "blob-small", "tiny\n")
	idOver := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "-w", "blob-over"))
	idSmall := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "-w", "blob-small"))
	// A raw tree, written as it is: git on Windows refuses such a path in its index, and a tree holds it all the same.
	var raw []byte
	for _, e := range []struct{ name, id string }{
		{"a.txt", strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD:a.txt"))},
		{"tail", idSmall},
		{"tail\n", idOver},
	} {
		id, err := hex.DecodeString(e.id)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, "100644 "+e.name+"\x00"...)
		raw = append(raw, id...)
	}
	write(t, dir, "tree-raw", string(raw))
	tree := strings.TrimSpace(testgit.Out(t, dir, "hash-object", "-t", "tree", "-w", "--literally", "tree-raw"))
	commitID := strings.TrimSpace(testgit.Out(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit-tree", tree, "-p", base, "-m", "two tails"))
	gitT(t, dir, "update-ref", "HEAD", commitID)
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--range", base+"..HEAD", "--max-target-megabytes", "1")
	want := "skipped, not read by gitleaks: " + strconv.Quote("tail\n") + ", " + itoa(len(over)) + " bytes"
	if code != 1 || !strings.Contains(out, want) || strings.Contains(out, "gitleaks: \"tail\",") {
		t.Errorf("tail and tail+newline: want %q only, got exit %d:\n%s%s", want, code, out, errb)
	}
}

// The scan reads no display setting of the repository it scans: with each setting of displaySettings given a hostile
// value in the repository's config, a secret in the root commit and one in a later commit are both found (the
// widened item 1 of 7766714764, one row for each setting).
//
// What it costs when this fails: a repository's own config changes what git prints to gitleaks and to hatch's count,
// so a commit's text is not read and the run is green.
func TestNoDisplaySettingOfTheRepositoryChangesWhatIsRead(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	hostile := map[string]string{
		"log.showRoot": "false", "log.decorate": "full", "log.abbrevCommit": "true", "log.date": "relative",
		"log.mailmap": "true", "diff.noprefix": "true", "diff.mnemonicPrefix": "true", "diff.srcPrefix": "x/", "diff.dstPrefix": "y/", "core.quotePath": "false",
		"diff.relative": "true", "diff.ignoreSubmodules": "all", "color.ui": "always", "color.diff": "always",
	}
	for _, s := range displaySettings() {
		// The settings that name a program, and the signature check, have their rows in display_test.go, which need a
		// marker file and a signed commit to bite; the submodule's diff, the fetch and the commit-graph file have
		// theirs in reach_test.go, which need a submodule, a missing object and a file of the git folder.
		if strings.HasPrefix(s[0], "gpg.") || strings.HasPrefix(s[0], "core.") && s[0] != "core.quotePath" || s[0] == "credential.helper" || s[0] == "log.showSignature" ||
			s[0] == "diff.submodule" || s[0] == "protocol.allow" {
			continue
		}
		if _, ok := hostile[s[0]]; !ok {
			t.Errorf("%s is forced by the scan and has no hostile row", s[0])
		}
	}
	for key, value := range hostile {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"k0é.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"}, map[string]string{"k1.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
			gitT(t, dir, "config", key, value)
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--ref", "HEAD")
			if code != 1 || !strings.Contains(out+errb, "k0") || !strings.Contains(out+errb, "k1.txt") {
				t.Errorf("%s=%s: want red for both files, got exit %d:\n%s%s", key, value, code, out, errb)
			}
		})
	}
}
