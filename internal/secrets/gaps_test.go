package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// The rows of the five gaps a swap from gragas's own secrets scan to hatch
// secrets would open, and of the run that names no mode. Each is red at v0.9.0.

// Nothing in the repository silences a finding: a .gitleaksignore in the work
// tree's root, tracked or not, which gitleaks v8.30.1 reads in every mode; a
// gitleaks:allow comment, which gitleaks honours unless told not to; a path
// holding gitleaks.toml, which gitleaks's default allow-list skips unread; and
// a .gitleaksignore at any other path of what is scanned. Each is planted on the
// real gitleaks, with a clean control.
//
// What it costs when this fails: a branch silences the scan with a file or a
// comment of its own, and the guard passes the secret it holds.
func TestNothingSilencesAFinding(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := tokenForTest(t)
	scan := func(dir string, args ...string) (int, string) {
		t.Helper()
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if strings.Contains(out+errb, secret) {
			t.Errorf("the token is in the output:\n%s%s", out, errb)
		}
		return code, out + errb
	}
	leak := func(t *testing.T, name, body string) string {
		dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
		commit(t, dir, "leak", map[string]string{name: body})
		return dir
	}

	// A root .gitleaksignore that names the finding, left untracked, as a
	// person's own working file would be: gitleaks reads it from disk.
	dir := leak(t, "a.txt", "token = "+secret+"\n")
	if err := os.WriteFile(filepath.Join(dir, ".gitleaksignore"), []byte("a.txt:github-pat:1\na.txt:generic-api-key:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := scan(dir, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(out, ".gitleaksignore is in the work tree's root") {
		t.Errorf("a root .gitleaksignore naming the finding: exit %d, want red by name:\n%s", code, out)
	}

	dir = leak(t, "a.txt", "token = "+secret+" # gitleaks:allow\n")
	if code, out := scan(dir, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(out, "gitleaks exited 1") {
		t.Errorf("a gitleaks:allow comment: exit %d, want gitleaks's red:\n%s", code, out)
	}

	dir = leak(t, filepath.Join("docs", "gitleaks.toml"), "token = \""+secret+"\"\n")
	if code, out := scan(dir, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(out, `"docs/gitleaks.toml" holds gitleaks.toml`) {
		t.Errorf("a secret at docs/gitleaks.toml: exit %d, want red by name:\n%s", code, out)
	}

	dir = leak(t, filepath.Join("sub", ".gitleaksignore"), "a.txt:github-pat:1\n")
	if code, out := scan(dir, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(out, `"sub/.gitleaksignore" is a .gitleaksignore in what is scanned`) {
		t.Errorf("a tracked sub/.gitleaksignore: exit %d, want red by name:\n%s", code, out)
	}

	// A root .gitleaks.toml whose allow-list drops every path: with no --config
	// gitleaks takes it as its config, tracked or not, in every mode.
	allowAll := "[allowlist]\npaths = ['''.*''']\n"
	rootToml := "a .gitleaks.toml is in the work tree's root"
	dir = leak(t, "a.txt", "token = "+secret+"\n")
	if err := os.WriteFile(filepath.Join(dir, ".gitleaks.toml"), []byte(allowAll), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"--all":    {"--all"},
		"--tree":   {"--tree"},
		"--range":  {"--range", "HEAD~1..HEAD"},
		"--ref":    {"--ref", "HEAD"},
		"--staged": {"--staged"},
	} {
		if code, out := scan(dir, args...); code != 1 || !strings.Contains(out, rootToml) {
			t.Errorf("an untracked root .gitleaks.toml, %s: exit %d, want red by name:\n%s", name, code, out)
		}
	}
	// Named --config shuts it: gitleaks then reads the caller's config, and the token is found.
	def := filepath.Join(t.TempDir(), "default.toml")
	if err := os.WriteFile(def, []byte("[extend]\nuseDefault = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := scan(dir, "--config", def, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(out, "gitleaks exited 1") {
		t.Errorf("a root .gitleaks.toml with a --config named: exit %d, want gitleaks's red:\n%s", code, out)
	}
	// Tracked in a commit before the range, the token added in the range.
	dir = repo(t, map[string]string{"a.txt": "nothing here\n", ".gitleaks.toml": allowAll})
	commit(t, dir, "leak", map[string]string{"b.txt": "token = " + secret + "\n"})
	if code, out := scan(dir, "--range", "HEAD~1..HEAD"); code != 1 || !strings.Contains(out, rootToml) {
		t.Errorf("a root .gitleaks.toml tracked before the range: exit %d, want red by name:\n%s", code, out)
	}

	dir = leak(t, "b.txt", "nothing here either\n")
	if code, out := scan(dir, "--range", "HEAD~1..HEAD"); code != 0 || !strings.Contains(out, "green, 1 commits scanned") {
		t.Errorf("the clean control: exit %d, want green:\n%s", code, out)
	}
}

// A shallow clone and a grafts file are refused in the words hatch names uses
// for them, since git then shows a history other than the one the repository
// holds and both counts read the same cut history. The stand-in gitleaks
// counts what git counts, so only the refusal can make these red.
//
// What it costs when this fails: a CI checkout of depth 1, or a grafts file,
// hides commits from both counts, and the scan is green on what it never read.
func TestAShallowCloneOrAGraftsFileIsRefused(t *testing.T) {
	t.Parallel()
	full := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	if code, out, errb := runSecrets(t, "--gitleaks", self(t), "--config", config(t, "two"), "--dir", full, "--ref", "HEAD"); code != 0 {
		t.Errorf("the full clone, the control: exit %d:\n%s%s", code, out, errb)
	}

	shallow := filepath.Join(t.TempDir(), "shallow")
	gitT(t, full, "clone", "-q", "--depth", "1", "file://"+filepath.ToSlash(full), shallow)
	gittest.Quiet(t, shallow)
	code, out, errb := runSecrets(t, "--gitleaks", self(t), "--config", config(t, "under"), "--dir", shallow, "--ref", "HEAD")
	if code != 1 || !strings.Contains(errb, "the clone is shallow: git shows its oldest commits without their parents, and the scan refuses it: run git fetch --unshallow") {
		t.Errorf("a shallow clone: exit %d, want red in names' words:\n%s%s", code, out, errb)
	}

	grafted := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	file := filepath.FromSlash(strings.TrimSpace(gitOut(t, grafted, "rev-parse", "--git-path", "info/grafts")))
	if !filepath.IsAbs(file) {
		file = filepath.Join(grafted, file)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	// HEAD with no parent: git shows one commit of the two.
	if err := os.WriteFile(file, []byte(strings.TrimSpace(revParse(t, grafted))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb = runSecrets(t, "--gitleaks", self(t), "--config", config(t, "under"), "--dir", grafted, "--ref", "HEAD")
	if code != 1 || !strings.Contains(errb, "info/grafts in the git folder: git gives a commit other parents than it has, and the scan refuses it: delete the file") {
		t.Errorf("a grafts file: exit %d, want red in names' words:\n%s%s", code, out, errb)
	}
}

// --tree reads the work tree's tracked files as they are on disk: an unstaged
// edit that adds a secret is red, a key deleted from disk but not yet from the
// index is not read, a clean tree is green, and no ref, stash, index entry or
// file moves. On the real gitleaks.
//
// What it costs when this fails: a release check passes a secret a person has
// written but not yet staged, or a scan of the tree changes the repository.
func TestTheTreeModeReadsUnstagedEdits(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := tokenForTest(t)
	dir := repo(t, map[string]string{"a.txt": "nothing here\n"})
	state := func() string {
		return gitOut(t, dir, "for-each-ref") + gitOut(t, dir, "stash", "list") + gitOut(t, dir, "status", "--porcelain") + gitOut(t, dir, "ls-files", "-s")
	}
	scan := func() (int, string) {
		t.Helper()
		before := state()
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--tree")
		if after := state(); after != before {
			t.Errorf("the scan moved a ref, the stash, the index or the work tree:\n%s\n%s", before, after)
		}
		if strings.Contains(out+errb, secret) {
			t.Errorf("the token is in the output:\n%s%s", out, errb)
		}
		return code, out + errb
	}
	if code, out := scan(); code != 0 || !strings.Contains(out, "green, the work tree scanned") {
		t.Errorf("a clean tree: exit %d, want green:\n%s", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("token = "+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := scan(); code != 1 || !strings.Contains(out, "gitleaks exited 1") {
		t.Errorf("an unstaged edit that adds a secret: exit %d, want gitleaks's red:\n%s", code, out)
	}
	gitT(t, dir, "checkout", "--", "a.txt")
	commit(t, dir, "key", map[string]string{"k.txt": "token = " + secret + "\n"})
	if err := os.Remove(filepath.Join(dir, "k.txt")); err != nil {
		t.Fatal(err)
	}
	if code, out := scan(); code != 0 || !strings.Contains(out, "green, the work tree scanned") {
		t.Errorf("a key deleted from disk, unstaged: exit %d, want green:\n%s", code, out)
	}
}

// A pass that has nothing to read is green when gitleaks's count and git's are
// both 0, in one line, and red when they differ. On the real gitleaks: a
// delete-only commit, an empty range and a staged delete each count 0 on both
// sides; the stand-in gitleaks that counts 1 of an empty range is red.
//
// What it costs when this fails: a push or a commit that only deletes is red
// for ever, or a gitleaks that read a commit git does not count passes.
func TestAnEmptyPassIsGreenWhenBothCountsAreZero(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "one\n", "b.txt": "two\n"})
	gitT(t, dir, "rm", "-q", "b.txt")
	commit(t, dir, "delete", nil)
	empty := "green, 0 commits add text: nothing to scan"
	for name, args := range map[string][]string{
		"a delete-only commit": {"--range", "HEAD~1..HEAD"},
		"an empty range":       {"--range", "HEAD..HEAD"},
	} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 0 || !strings.Contains(out, empty) {
			t.Errorf("%s: exit %d, want %q:\n%s%s", name, code, empty, out, errb)
		}
	}
	gitT(t, dir, "rm", "-q", "--cached", "a.txt")
	if code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--staged"); code != 0 || !strings.Contains(out, empty) {
		t.Errorf("a staged delete: exit %d, want %q:\n%s%s", code, empty, out, errb)
	}
	if code, out, errb := runSecrets(t, "--gitleaks", self(t), "--config", config(t, "under"), "--dir", dir, "--range", "HEAD..HEAD"); code != 1 || !strings.Contains(errb, "gitleaks scanned 1 commits of HEAD..HEAD and git counts 0") {
		t.Errorf("gitleaks counts 1 of an empty range: exit %d, want red:\n%s%s", code, out, errb)
	}
}

// --config named twice is two gitleaks passes over the same commits, one with
// each config, and every pass must be green: the stand-in records each pass's
// own config, and on the real gitleaks a key only the second config's rule
// knows is red by that pass, though the first pass is green.
//
// What it costs when this fails: a caller's second config is dropped, as the
// last --config of v0.9.0 won, and the keys only it knows pass.
func TestEachConfigIsAPassOfItsOwn(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	first, second := filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "second")
	code, out, errb := runSecrets(t, "--gitleaks", self(t), "--config", config(t, "record "+first), "--config", config(t, "record "+second), "--dir", dir, "--range", "HEAD~1..HEAD")
	if code != 0 || !strings.Contains(out, "by each of 2 configs") {
		t.Errorf("two configs on the stand-in: exit %d, want green by each:\n%s%s", code, out, errb)
	}
	for _, p := range []string{first, second} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Errorf("no pass was run with the config that records to %s", filepath.Base(p))
			continue
		}
		if n := strings.Count(string(b), "--config\n"); n != 1 {
			t.Errorf("the pass of %s was given %d --config, want 1:\n%s", filepath.Base(p), n, b)
		}
	}

	bin := realGitleaks(t)
	key := "hatchkey-" + plant(t)
	commit(t, dir, "key", map[string]string{"k.txt": "value " + key + "\n"})
	write := func(name, body string) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	def := write("default.toml", "[extend]\nuseDefault = true\n")
	own := write("key.toml", "[[rules]]\nid = \"hatch-test-key\"\nregex = '''hatchkey-[0-9a-z]{24}'''\n")
	// The key's config first: v0.9.0 kept only the last --config, the default, which knows no such key.
	code, out, errb = runSecrets(t, "--gitleaks", bin, "--config", own, "--config", def, "--dir", dir, "--range", "HEAD~1..HEAD")
	if code != 1 || !strings.Contains(errb, "with --config "+own+": gitleaks exited 1") || strings.Contains(out+errb, key) {
		t.Errorf("a key only the first config knows: exit %d, want red by its pass, and the key in the output: %v\n%s%s", code, strings.Contains(out+errb, key), out, errb)
	}
	if code, out, errb := runSecrets(t, "--gitleaks", bin, "--config", def, "--dir", dir, "--range", "HEAD~1..HEAD"); code != 0 {
		t.Errorf("the default config alone, the control: exit %d:\n%s%s", code, out, errb)
	}
}

// A run that names no mode is a usage error, exit 2, with a line naming the
// modes, so a caller's `hatch secrets $SCAN` with SCAN empty fails loud; and
// --all is v0.9.0's run with no mode, the same log options before gitleaks.
//
// What it costs when this fails: an empty variable in a caller's line quietly
// widens a staged or range check to every ref, or --all reads less than v0.9.0 did.
func TestARunWithNoModeIsAUsageError(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	for name, args := range map[string][]string{
		"no mode":            {"--gitleaks", self(t), "--dir", dir},
		"an empty variable":  {"--gitleaks", self(t), "--dir", dir, ""},
		"a mode turned off":  {"--gitleaks", self(t), "--dir", dir, "--staged=false"},
		"two modes":          {"--gitleaks", self(t), "--dir", dir, "--all", "--staged"},
		"--all with --tree":  {"--gitleaks", self(t), "--dir", dir, "--all", "--tree"},
		"--all with --range": {"--gitleaks", self(t), "--dir", dir, "--all", "--range", "a..b"},
	} {
		code, out, errb := runSecrets(t, args...)
		if code != 2 {
			t.Errorf("%s: exit %d, want 2:\n%s%s", name, code, out, errb)
		}
		if name != "an empty variable" && !strings.Contains(errb, "name one mode: --all, --range <base>..<head>, --ref <ref>, --staged or --tree") {
			t.Errorf("%s: stderr names no mode:\n%s", name, errb)
		}
	}
	code, errb, argv := recordRun(t, dir, "--all")
	if want := "--full-history --all --no-ext-diff --no-textconv --text --diff-merges=first-parent --no-renames --no-show-signature --ignore-submodules=none"; code != 0 || logOpts(argv) != want {
		t.Errorf("--all: exit %d, log options %q, want v0.9.0's %q:\n%s", code, logOpts(argv), want, errb)
	}
}
