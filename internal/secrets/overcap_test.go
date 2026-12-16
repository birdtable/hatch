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
	want := "skipped, not read by gitleaks: big.txt, " + itoa(len(over)) + " bytes, over the cap of 1 MB"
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
	if code != 1 || !strings.Contains(out, "skipped, not read by gitleaks: big.txt, "+itoa(len(over))+" bytes") || strings.Contains(out, "gitleaks: mid.txt") {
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
