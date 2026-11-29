package secrets

import (
	"strings"
	"testing"
)

// --ref names the history of one ref: its own count is git's count of the
// commits reachable from it that add text, held as a range's is, and a name git
// knows as no commit is red. gitleaks is given the commit's full name, never
// the caller's text. --ref is never given with --range or --staged.
//
// What it costs when this fails: a gitleaks that read fewer commits than the
// ref's history holds is green on it, or a ref spelled as an option widens or
// empties what gitleaks reads, or a command that names two scans runs one.
func TestARefIsGreenOnlyWhenGitleaksCountsItsWholeHistory(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"}, map[string]string{"c.txt": "three\n"})
	commit(t, dir, "empty", nil)
	rows := []struct {
		name, mode, ref, want string
		code                  int
	}{
		{"as many", "three", "HEAD", "green, 3 commits scanned", 0},
		{"a sha", "three", strings.TrimSpace(revParse(t, dir)), "green, 3 commits scanned", 0},
		{"a branch", "two", "main~2", "green, 2 commits scanned", 0},
		{"under-reported", "two", "HEAD", "gitleaks scanned 2 commits of HEAD and git counts 3", 1},
		{"over-reported", "clean", "main~2", "gitleaks scanned 3 commits of main~2 and git counts 2", 1},
		{"no count", "nocount", "HEAD", "holds 0 counts", 1},
		{"zero counted", "none", "HEAD", "scanned 0 commits", 1},
		{"unknown ref", "three", "no-such-ref", `git knows no commit named "no-such-ref"`, 1},
		{"an option", "three", "--all", `git knows no commit named "--all"`, 1},
	}
	for _, r := range rows {
		code, out, errb := runSecrets(t, "--gitleaks", self(t), "--config", config(t, r.mode), "--dir", dir, "--ref", r.ref)
		if code != r.code || !strings.Contains(out+errb, r.want) {
			t.Errorf("%s: exit %d, want %d with %q:\n%s%s", r.name, code, r.code, r.want, out, errb)
		}
	}
	head := strings.TrimSpace(revParse(t, dir))
	code, errb, argv := recordRun(t, dir, "--ref", "HEAD")
	opts := strings.Fields(logOpts(argv))
	if code != 1 || len(opts) == 0 || opts[len(opts)-1] != head || strings.Contains(logOpts(argv), "--all") {
		// The stand-in records one commit, and HEAD's history counts three: red,
		// with the log options it was given.
		t.Errorf("--ref HEAD: exit %d, the log options %q end in HEAD's full name %s and hold no --all:\n%s", code, logOpts(argv), head, errb)
	}
	for name, args := range map[string][]string{
		"with --range":  {"--ref", "HEAD", "--range", "a..b"},
		"range first":   {"--range", "a..b", "--ref", "HEAD"},
		"with --staged": {"--ref", "HEAD", "--staged"},
		"an empty ref":  {"--ref", ""},
	} {
		if code, _, _ := runSecrets(t, append([]string{"--dir", dir}, args...)...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
}

// The ruling's four cases on the real gitleaks, in the push tier: a secret on a
// side branch HEAD does not reach is green under --ref HEAD and red with no
// flag, which still reads every ref; the same secret brought into HEAD's
// history is red under --ref HEAD; and a history of two roots is read whole,
// a secret in the second root's own commit red, a clean one green on the count
// git gives.
//
// What it costs when this fails: --ref reads less than the ref's history, a
// root commit above all, which a range cannot name, and a pipeline that scans
// its tip passes a secret in it; or no flag stops reading every ref.
func TestTheRealGitleaksReadsTheHistoryOfOneRef(t *testing.T) {
	t.Parallel()
	bin := realGitleaksInPush(t)
	scan := func(dir string, args ...string) (int, string) {
		t.Helper()
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		return code, out + errb
	}
	secret := tokenForTest(t)
	dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
	gitT(t, dir, "checkout", "-q", "-b", "side")
	commit(t, dir, "side", map[string]string{"k.txt": "token = " + secret + "\n"})
	gitT(t, dir, "checkout", "-q", "main")
	commit(t, dir, "work", map[string]string{"m.txt": "work\n"})
	if code, out := scan(dir, "--ref", "HEAD"); code != 0 || !strings.Contains(out, "green, 2 commits scanned") {
		t.Errorf("a secret on a side branch HEAD does not reach, --ref HEAD: exit %d, want green on 2 commits:\n%s", code, out)
	}
	if code, out := scan(dir); code != 1 || strings.Contains(out, secret) || !strings.Contains(out, "gitleaks exited 1") {
		t.Errorf("the same, with no flag: exit %d, want gitleaks's red, and the token in the output: %v\n%s", code, strings.Contains(out, secret), out)
	}
	gitT(t, dir, "merge", "-q", "--no-ff", "side", "-m", "merge")
	if code, out := scan(dir, "--ref", "HEAD"); code != 1 || strings.Contains(out, secret) || !strings.Contains(out, "gitleaks exited 1") {
		t.Errorf("the secret in HEAD's history, --ref HEAD: exit %d, want gitleaks's red, and the token in the output: %v\n%s", code, strings.Contains(out, secret), out)
	}

	// Two roots, main's and an orphan's merged into main, a secret in one root
	// at a time: only that root commit's own diff holds it, since the root's next
	// commit takes it out. A <base>..<head> leaves out its base, a root, and every
	// root is read here.
	for _, in := range []string{"main", "other"} {
		rooted := tokenForTest(t)
		two := twoRoots(t, in, "token = "+rooted+"\n")
		if code, out := scan(two, "--ref", "HEAD"); code != 1 || strings.Contains(out, rooted) || !strings.Contains(out, "gitleaks exited 1") {
			t.Errorf("a secret in %s's root of two, --ref HEAD: exit %d, want gitleaks's red, and the token in the output: %v\n%s", in, code, strings.Contains(out, rooted), out)
		}
	}
	// Each root, each root's next commit, and the merge, which adds the other
	// root's file to main.
	if code, out := scan(twoRoots(t, "", ""), "--ref", "HEAD"); code != 0 || !strings.Contains(out, "green, 5 commits scanned") {
		t.Errorf("a clean history of two roots, --ref HEAD: exit %d, want green on 5 commits:\n%s", code, out)
	}
}

// twoRoots is a repository whose main holds two roots: its own, and an
// orphan's merged in. Each root adds its file and the root's next commit
// changes it; the root named by in ("main" or "other") adds body first.
func twoRoots(t *testing.T, in, body string) string {
	t.Helper()
	first := func(root string) string {
		if root == in {
			return body
		}
		return "first of " + root + "\n"
	}
	dir := repo(t, map[string]string{"a.txt": first("main")}, map[string]string{"a.txt": "next of main\n"})
	gitT(t, dir, "checkout", "-q", "--orphan", "other")
	gitT(t, dir, "rm", "-q", "-r", "-f", ".")
	commit(t, dir, "other root", map[string]string{"o.txt": first("other")})
	commit(t, dir, "other next", map[string]string{"o.txt": "next of other\n"})
	gitT(t, dir, "checkout", "-q", "-f", "main")
	gitT(t, dir, "merge", "-q", "--no-ff", "--allow-unrelated-histories", "other", "-m", "join")
	gitT(t, dir, "branch", "-q", "-D", "other")
	return dir
}
