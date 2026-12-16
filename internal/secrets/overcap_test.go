package secrets

import (
	"strconv"
	"strings"
	"testing"
)

// A file over the cap is named as skipped, with its size, and a file under it is still scanned.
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
	if code != 0 || !strings.Contains(out, want) || !strings.Contains(out, "1 files over the cap went unread") {
		t.Errorf("a secret in a file over the cap: want green with the file named and its size, got exit %d:\n%s%s", code, out, errb)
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
		if code != 0 || !strings.Contains(out, want) || !strings.Contains(out, "1 files over the cap went unread") {
			t.Errorf("%s: want green with %s named and its size, got exit %d:\n%s%s", what, name, code, out, errb)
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
	if code != 0 || !strings.Contains(out, "skipped, not read by gitleaks: \"big.txt\", ") || strings.Contains(out, "\"sub\"") || !strings.Contains(out, "1 files over the cap went unread") {
		t.Errorf("a range that adds a submodule and a big file: want green with only big.txt named, got exit %d:\n%s%s", code, out, errb)
	}
}
