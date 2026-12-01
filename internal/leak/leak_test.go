package leak

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	res, err := proc.Run(t.Context(), proc.Cmd{Path: gitPath, Args: full, Dir: dir, Env: append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull), Timeout: time.Minute, MaxOutput: 1 << 24, Drain: proc.DefaultDrain})
	out := append(res.Stdout, res.Stderr...)
	if err != nil || res.Code != 0 {
		t.Fatalf("git %v: %v, exit %d\n%s", args, err, res.Code, out)
	}
	return strings.TrimSpace(string(out))
}

// push makes a repository with a base commit and a second commit that writes files, and returns the folder and the
// variable value a hook would give: the second commit over the first.
func push(t *testing.T, files map[string]string, message string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "README")
	git(t, dir, "commit", "-q", "-m", "base")
	base := git(t, dir, "rev-parse", "HEAD")
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
	}
	git(t, dir, "commit", "-q", "-m", message)
	return dir, git(t, dir, "rev-parse", "HEAD") + ":" + base
}

// topic is the name of the ref a test pushes unless it names another: refs/heads/topic, as the hex a hook gives.
var topic = hex.EncodeToString([]byte("refs/heads/topic"))

// leak runs the check. A pair of the refs variable given as two shas is given the name topic, so a test that is
// not about the name reads as it did; leakExact gives the value as it is.
func leak(t *testing.T, dir string, env ...string) (int, string, string) {
	t.Helper()
	env = slices.Clone(env)
	for i, kv := range env {
		v, ok := strings.CutPrefix(kv, RefsVar+"=")
		if !ok {
			continue
		}
		pairs := strings.Split(v, ",")
		for j, p := range pairs {
			if strings.Count(p, ":") == 1 && full(strings.Split(p, ":")[0]) {
				pairs[j] = p + ":" + topic
			}
		}
		env[i] = RefsVar + "=" + strings.Join(pairs, ",")
	}
	return leakExact(t, dir, env...)
}

func leakExact(t *testing.T, dir string, env ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	environ := append(os.Environ(), "NAMES_FILE="+filepath.Join(t.TempDir(), "none"))
	code := Run(context.Background(), dir, append(environ, env...), []string{"--names-list-env", "NAMES_FILE"}, &out, &errb)
	return code, out.String(), errb.String()
}

// A change under hooks/ is refused and named, and HATCH_ALLOW_HOOKS=1 lets the run on, naming the files it allowed.
//
// What it costs when this fails: a push changes what runs on every clone's next push with nobody having said so.
func TestAChangeUnderHooksIsRefusedUnlessAllowed(t *testing.T) {
	dir, refs := push(t, map[string]string{"hooks/pre-push": "#!/bin/sh\n"}, "change a hook")
	_, base, _ := strings.Cut(refs, ":")
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	code, out, errb := leak(t, dir, RefsVar+"="+refs)
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") || !strings.Contains(out, "hooks refused") {
		t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
	}
	code, out, errb = leak(t, dir, RefsVar+"="+refs, AllowHooksVar+"=1")
	if !strings.Contains(out, "hooks ok, "+AllowHooksVar+"=1 allowed hooks/pre-push") || !strings.Contains(out, "public-text ok") {
		t.Errorf("allowed? exit %d\nout %s\nerr %s", code, out, errb)
	}
	if code != 2 || !strings.Contains(errb, "names") {
		t.Errorf("a list that cannot be read is exit 2 at the names step, got %d\n%s", code, errb)
	}
}

// A line, a path and a commit message the patterns refuse are exit 1 with their place and class, and the text itself
// is never printed.
//
// What it costs when this fails: the push publishes what the pull request's public-text check would have refused,
// or the refusal prints the secret it found.
func TestPublicTextIsRefusedByPlaceAndNeverPrinted(t *testing.T) {
	word := "PD" + "-225"
	dir, refs := push(t, map[string]string{"notes.txt": "fine\nsee " + word + "\n", word + ".md": "x\n"}, "mention "+word)
	code, out, errb := leak(t, dir, RefsVar+"="+refs)
	if code != 1 || !strings.Contains(out, "public-text refused") {
		t.Fatalf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if strings.Contains(out+errb, word) {
		t.Errorf("the refusal printed the text it found:\n%s%s", out, errb)
	}
	for _, want := range []string{"notes.txt, line 2: a decision id", "the path of file", "message line 1: a decision id"} {
		if !strings.Contains(errb, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, errb)
		}
	}
}

// A run that cannot read what leaves refuses: no refs, a ref that is not HEAD, a remote commit the clone lacks.
//
// What it costs when this fails: a push whose range is unknown passes as clean.
func TestARunThatCannotReadTheRangeIsExit2(t *testing.T) {
	dir, refs := push(t, map[string]string{"a.txt": "a\n"}, "add a")
	head, remote, _ := strings.Cut(refs, ":")
	for name, env := range map[string]string{
		"no variable":     "",
		"not an entry":    RefsVar + "=nonsense",
		"not the HEAD":    RefsVar + "=" + remote + ":" + remote,
		"remote not here": RefsVar + "=" + head + ":" + strings.Repeat("a", 40),
	} {
		var extra []string
		if env != "" {
			extra = []string{env}
		}
		code, out, errb := leak(t, dir, extra...)
		if code != 2 || strings.Contains(out, " ok") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}

// A name on the private list, one regular expression a line, is exit 1 at the names step with its place, and neither
// the name nor its entry is printed; a text with none passes the step.
//
// What it costs when this fails: a push publishes a name the list holds, or the refusal prints the list's entry.
func TestANameOnTheListIsRefusedAndNeverPrinted(t *testing.T) {
	word := "zork" + "mid"
	dir, refs := push(t, map[string]string{"a.txt": "fine\nsay " + strings.ToUpper(word) + " here\n"}, "add a")
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+list)
	if code != 1 || !strings.Contains(out, "names refused") || !strings.Contains(errb, "a.txt, line 2: a name on the private list") {
		t.Fatalf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if all := strings.ToLower(out + errb); strings.Contains(all, word) || strings.Contains(all, "zork(") {
		t.Errorf("the refusal printed the name or its entry:\n%s%s", out, errb)
	}
	clean, refs2 := push(t, map[string]string{"b.txt": "fine\n"}, "add b")
	_, out, _ = leak(t, clean, RefsVar+"="+refs2, "NAMES_FILE="+list)
	if !strings.Contains(out, "names ok") {
		t.Errorf("a clean range passes the names step:\n%s", out)
	}
}

// With HATCH_HOOK_REFS unset the run checks HEAD against its merge base with the base ref, and still refuses a hooks change.
//
// What it costs when this fails: a push through a hook that runs the task directly is refused for a variable it never gets.
func TestWithoutRefsTheRangeIsHeadAgainstTheBase(t *testing.T) {
	dir, refs := push(t, map[string]string{"hooks/pre-push": "#!/bin/sh\n"}, "change a hook")
	_, base, _ := strings.Cut(refs, ":")
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	code, out, errb := leak(t, dir)
	if code != 1 || !strings.Contains(errb, "hooks/pre-push") || !strings.Contains(out, "hooks refused") {
		t.Errorf("refused without refs? exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// The gitleaks pin is the base ref's tools/gitleaks.mod and sum, and a branch that edits them is not read.
//
// What it costs when this fails: a branch names its own program as gitleaks and passes its own secrets step.
func TestTheGitleaksPinIsTheBaseRefsNotTheBranchs(t *testing.T) {
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	write := func(name, text string) {
		p := filepath.Join(dir, "tools", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "tools/"+name)
	}
	write("gitleaks.mod", "module pinned\n")
	write("gitleaks.sum", "pinned sum\n")
	git(t, dir, "commit", "-q", "-m", "pin")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	write("gitleaks.mod", "module planted\n\nreplace x => ./mine\n")
	write("gitleaks.sum", "planted sum\n")
	git(t, dir, "commit", "-q", "-m", "plant")
	r := &runner{ctx: context.Background(), git: gitrun.Git{Path: mustGit(t), Timeout: time.Minute, MaxOutput: 1 << 24}, top: dir, baseRef: "refs/remotes/origin/main"}
	out := t.TempDir()
	mod, err := r.pinFrom(out)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(mod)
	sum, _ := os.ReadFile(filepath.Join(out, "go.sum"))
	if string(got) != "module pinned\n" || string(sum) != "pinned sum\n" {
		t.Errorf("the pin read is %q and %q, want the base ref's", got, sum)
	}
	r.baseRef = "refs/remotes/origin/none"
	if _, err := r.pinFrom(t.TempDir()); err == nil {
		t.Errorf("a base ref with no pin is not an error")
	}
}

func mustGit(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not on PATH")
	}
	return p
}

// The scanner is built in a folder of its own: a pushed tree with a vendor/ at the pin's module path is not what is
// built, and a caller's GOFLAGS and GOWORK do not change that.
//
// What it costs when this fails: a branch commits its own program under vendor/ and passes its own secrets step.
func TestTheScannerIsBuiltFromTheBaseRefsPinAndNotTheTreesVendor(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
	// A pin of one tool in a module that is not fetched: with no vendor/ in play, the build fails on its sum.
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	put := func(name, text string) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
	}
	put("tools/gitleaks.mod", "module pin\n\ngo 1.21\n\ntool example.com/gitleaks\n\nrequire example.com/gitleaks v1.0.0\n")
	put("tools/gitleaks.sum", "")
	put("go.mod", "module pushed\n\ngo 1.21\n\ntool example.com/gitleaks\n\nrequire example.com/gitleaks v1.0.0\n")
	put("vendor/modules.txt", "# example.com/gitleaks v1.0.0\n## explicit\nexample.com/gitleaks\n")
	put("vendor/example.com/gitleaks/main.go", "package main\n\nfunc main() { println(\"vendored program\") }\n")
	git(t, dir, "commit", "-q", "-m", "pin and a vendor")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	r := &runner{ctx: context.Background(), git: gitrun.Git{Path: mustGit(t), Timeout: time.Minute, MaxOutput: 1 << 24}, top: dir, baseRef: "refs/remotes/origin/main", timeout: time.Minute,
		environ: append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off")}
	// The tree's own go.mod declares the tool, so a build in the tree would find it.
	bin, err := r.gitleaks()
	if err == nil {
		t.Fatalf("the scanner built from the tree's vendor/: %s", bin)
	}
	// Built from the pin alone, the build stops on the pin's own sum: the tree's vendor/ was not read.
	if !strings.Contains(err.Error(), "go.sum") {
		t.Errorf("the build stopped, but not on the pin's sum: %v", err)
	}
}

// repoWithConfig makes a repository whose base ref holds a root .gitleaks.toml with the text base, then a second
// commit that changes it to pushed, and returns the folder.
func repoWithConfig(t *testing.T, base, pushed string) string {
	t.Helper()
	dir := t.TempDir()
	gittest.Init(t, dir, "-b", "main")
	write := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, ".gitleaks.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", ".gitleaks.toml")
	}
	write(base)
	git(t, dir, "commit", "-q", "-m", "config")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	write(pushed)
	git(t, dir, "commit", "-q", "-m", "loosen")
	return dir
}

func configRunner(t *testing.T, dir string) *runner {
	t.Helper()
	return &runner{ctx: context.Background(), git: gitrun.Git{Path: mustGit(t), Timeout: time.Minute, MaxOutput: 1 << 24}, top: dir, baseRef: "refs/remotes/origin/main", timeout: time.Minute}
}

// A root .gitleaks.toml at the base ref is the scan's config, and a base with none gives no config.
//
// What it costs when this fails: a repository whose rules and allow-list live in its root .gitleaks.toml can never
// pass the secrets step, or is scanned without them.
func TestARootGitleaksConfigAtTheBaseIsTheScansConfig(t *testing.T) {
	dir := repoWithConfig(t, "useDefault = true\n", "useDefault = true\n# changed\n")
	got, err := configRunner(t, dir).baseConfig(t.TempDir())
	if err != nil || got == "" {
		t.Fatalf("no config named for a base that holds one: %q, %v", got, err)
	}
	if text, _ := os.ReadFile(got); string(text) != "useDefault = true\n" {
		t.Errorf("the config read is %q", text)
	}
	r := configRunner(t, dir)
	r.baseRef = "refs/remotes/origin/none"
	if got, err := r.baseConfig(t.TempDir()); got != "" || err != nil {
		t.Errorf("a ref with no config named %q, %v; want none and no error", got, err)
	}
}

// A config loosened in the pushed range is not used: the base ref's is.
//
// What it costs when this fails: a push adds an allow-list for its own finding and passes its own secrets step.
func TestAConfigLoosenedInThePushedRangeIsNotUsed(t *testing.T) {
	dir := repoWithConfig(t, "useDefault = true\n", "[allowlist]\npaths = ['''.*''']\n")
	got, err := configRunner(t, dir).baseConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(got); string(text) != "useDefault = true\n" {
		t.Errorf("the config read is %q, want the base ref's", text)
	}
}

// A red secrets step prints hatch secrets' reason, not an empty one.
//
// What it costs when this fails: the refusal reads "secrets: " and the author cannot tell what to fix.
func TestARedSecretsStepPrintsItsReason(t *testing.T) {
	dir, refs := push(t, map[string]string{".gitleaksignore": "x\n"}, "add an ignore file")
	head, base, _ := strings.Cut(refs, ":")
	r := configRunner(t, dir)
	code, msg := r.scan([]span{{base: base, head: head}}, filepath.Join(t.TempDir(), "gitleaks"))
	if code != exitRefused || !strings.HasPrefix(msg, "hatch secrets: red: a .gitleaksignore is in the work tree's root") || strings.Contains(msg, "\n") {
		t.Errorf("exit %d, reason %q", code, msg)
	}
	if got := redReason("findings\n", "first\nsecond\n"); got != "first" {
		t.Errorf("the first stderr line is the reason, got %q", got)
	}
	if got := redReason("only stdout\n", ""); got != "only stdout" {
		t.Errorf("with no stderr the stdout is the reason, got %q", got)
	}
}

// A push of an annotated tag hands the hook the tag object's sha, and the run reads the commit it names: the tag
// of HEAD passes the spans as the commit does (the run reaches the names step), a lightweight tag (the commit's
// own sha) still does, and a tag of another commit is still refused as not HEAD.
//
// What it costs when this fails: no release can be tagged, every library's tags being annotated.
func TestAnAnnotatedTagPushIsReadAsTheCommitItNames(t *testing.T) {
	dir, refs := push(t, map[string]string{"a.txt": "fine\n"}, "add a")
	head, base, _ := strings.Cut(refs, ":")
	git(t, dir, "tag", "-a", "-m", "release", "v1.0.0", head)
	git(t, dir, "tag", "-a", "-m", "older", "v0.9.0", base)
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	tagObj := git(t, dir, "rev-parse", "refs/tags/v1.0.0")
	older := git(t, dir, "rev-parse", "refs/tags/v0.9.0")
	if tagObj == head {
		t.Fatal("the tag is not an annotated object")
	}
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 40)
	for name, pushed := range map[string]string{"annotated": tagObj + ":" + zero, "lightweight": head + ":" + zero} {
		_, out, errb := leak(t, dir, RefsVar+"="+pushed, "NAMES_FILE="+list)
		if !strings.Contains(out, "names ok") || strings.Contains(errb, "HEAD") {
			t.Errorf("%s tag push did not reach the names step:\nout %s\nerr %s", name, out, errb)
		}
	}
	code, out, errb := leak(t, dir, RefsVar+"="+older+":"+zero, "NAMES_FILE="+list)
	if code != 2 || !strings.Contains(errb, "not this run's HEAD") {
		t.Errorf("a tag of another commit: exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// A new empty file whose path holds a name on the list is refused at the names step by its place, and the name is
// never printed: git prints no path line for an empty file, so the diff alone never shows it.
//
// What it costs when this fails: a push publishes a private name in the path of a file with no content.
func TestAnEmptyFileWhoseNameHoldsAPrivateNameIsRefused(t *testing.T) {
	word := "zork" + "mid"
	dir, refs := push(t, map[string]string{"dir/" + word + ".txt": ""}, "add an empty file")
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := leak(t, dir, RefsVar+"="+refs, "NAMES_FILE="+list)
	if code != 1 || !strings.Contains(out, "names refused") || !strings.Contains(errb, "the path of file") {
		t.Fatalf("exit %d\nout %s\nerr %s", code, out, errb)
	}
	if all := strings.ToLower(out + errb); strings.Contains(all, word) {
		t.Errorf("the refusal printed the name:\n%s%s", out, errb)
	}
}

// An annotated tag's own text, its name, tagger and message, is read as a commit's is: a session link in the
// message is refused at public-text and a name on the list at names, each by its place and never printed, and a
// tag of a tag is read through to its last message. A clean tag passes.
//
// What it costs when this fails: a release tag whose message names a session, an agent or a private name is
// published by a push every step passed, as the range of a tag of main's tip holds no commit.
func TestAnAnnotatedTagsOwnTextIsReadByPublicTextAndNames(t *testing.T) {
	word := "zork" + "mid"
	link := "https://claude.ai/code/" + "session_01abcdef"
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 40)
	cases := []struct {
		name, message, outer, refused string
	}{
		{"a session link", "release " + link, "", "public-text refused"},
		{"a listed name", "release " + word, "", "names refused"},
		{"a tag of a tag", "release", "see " + word, "names refused"},
		{"a clean tag", "release v1", "", ""},
	}
	for _, c := range cases {
		dir, refs := push(t, map[string]string{"a.txt": "fine\n"}, "add a")
		head, base, _ := strings.Cut(refs, ":")
		git(t, dir, "update-ref", "refs/remotes/origin/main", base)
		git(t, dir, "tag", "-a", "-m", c.message, "v1.0.0", head)
		pushed := git(t, dir, "rev-parse", "refs/tags/v1.0.0")
		if c.outer != "" {
			git(t, dir, "tag", "-a", "-m", c.outer, "v1.0.0-outer", "refs/tags/v1.0.0")
			pushed = git(t, dir, "rev-parse", "refs/tags/v1.0.0-outer")
		}
		code, out, errb := leak(t, dir, RefsVar+"="+pushed+":"+zero, "NAMES_FILE="+list)
		all := out + errb
		if c.refused == "" {
			if !strings.Contains(out, "names ok") || strings.Contains(all, "refused") {
				t.Errorf("%s: a clean tag was refused: exit %d\n%s", c.name, code, all)
			}
			continue
		}
		if code != 1 || !strings.Contains(out, c.refused) || !strings.Contains(errb, "the pushed tag object") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", c.name, code, out, errb)
		}
		if strings.Contains(strings.ToLower(all), word) || strings.Contains(all, "session_01abcdef") {
			t.Errorf("%s: the refusal printed the text:\n%s", c.name, all)
		}
	}
}

// A pushed tag of a tree names no commit: the run is exit 2 and reads no step as passed.
//
// What it costs when this fails: an object that is no commit is read as a pushed range.
func TestAPushedTagOfNoCommitIsExit2(t *testing.T) {
	dir, refs := push(t, map[string]string{"a.txt": "fine\n"}, "add a")
	head, _, _ := strings.Cut(refs, ":")
	git(t, dir, "tag", "-a", "-m", "tree", "tree-tag", head+"^{tree}")
	obj := git(t, dir, "rev-parse", "refs/tags/tree-tag")
	code, out, errb := leak(t, dir, RefsVar+"="+obj+":"+strings.Repeat("0", 40))
	if code != 2 || strings.Contains(out, " ok") {
		t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
	}
}

// The name of a pushed ref is what the push publishes: a branch's and a lightweight tag's name is read by
// public-text and by names, by its place and never its text, and a clean name passes.
//
// What it costs when this fails: a branch or tag named for a private tracker item, an agent or a listed name is
// published by a push every step passed, as no step is given a ref's name.
func TestAPushedRefNameIsReadByPublicTextAndNames(t *testing.T) {
	word := "zork" + "mid"
	decision := "P" + "D-182"
	list := filepath.Join(t.TempDir(), "names.txt")
	if err := os.WriteFile(list, []byte("# the list\nzork(mid|end)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	zero := strings.Repeat("0", 40)
	cases := []struct {
		name, ref, refused string
	}{
		{"a branch holding a decision id", "refs/heads/fix-" + decision, "public-text refused"},
		{"a branch holding a listed name", "refs/heads/" + word + "-fix", "names refused"},
		{"a lightweight tag holding a decision id", "refs/tags/v1-" + decision, "public-text refused"},
		{"a lightweight tag holding a listed name", "refs/tags/" + word, "names refused"},
		{"a clean branch", "refs/heads/fix-leak", ""},
		{"a clean lightweight tag", "refs/tags/v1.0.0", ""},
		{"a name with a comma", "refs/heads/a,b", ""},
	}
	for _, c := range cases {
		dir, refs := push(t, map[string]string{"a.txt": "fine\n"}, "add a")
		head, base, _ := strings.Cut(refs, ":")
		git(t, dir, "update-ref", "refs/remotes/origin/main", base)
		pair := head + ":" + zero + ":" + hex.EncodeToString([]byte(c.ref))
		code, out, errb := leakExact(t, dir, RefsVar+"="+pair, "NAMES_FILE="+list)
		all := out + errb
		if c.refused == "" {
			if !strings.Contains(out, "names ok") || strings.Contains(all, "refused") {
				t.Errorf("%s: a clean name was refused: exit %d\n%s", c.name, code, all)
			}
			continue
		}
		if code != 1 || !strings.Contains(out, c.refused) || !strings.Contains(errb, "the pushed ref name 1") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", c.name, code, out, errb)
		}
		if strings.Contains(strings.ToLower(all), word) || strings.Contains(all, decision) {
			t.Errorf("%s: the refusal printed the name:\n%s", c.name, all)
		}
	}
}

// A pair with no name, or a name that is not lower-case hex of a non-empty UTF-8 name, is exit 2 and no step passes.
//
// What it costs when this fails: a hook and a leak that disagree on the pair read the push with no name, and the
// gap is open with no sign.
func TestAPairWithoutAReadableNameIsExit2(t *testing.T) {
	dir, refs := push(t, map[string]string{"a.txt": "a\n"}, "add a")
	head, base, _ := strings.Cut(refs, ":")
	zero := strings.Repeat("0", 40)
	for name, pair := range map[string]string{
		"two fields":    head + ":" + base,
		"an empty name": head + ":" + base + ":",
		"upper-case":    head + ":" + base + ":" + strings.ToUpper(topic),
		"not hex":       head + ":" + base + ":zz",
		"odd length":    head + ":" + base + ":abc",
		"a NUL":         head + ":" + base + ":" + hex.EncodeToString([]byte("refs/heads/a\x00b")),
		"not UTF-8":     head + ":" + base + ":" + hex.EncodeToString([]byte("refs/heads/\xff")),
		"a fourth":      head + ":" + zero + ":" + topic + ":" + topic,
	} {
		code, out, errb := leakExact(t, dir, RefsVar+"="+pair)
		if code != 2 || strings.Contains(out, " ok") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
	}
}

const (
	soundGo = "package p\n\nfunc F() int { return 1 }\n"
	vetGo   = "package p\n\nimport \"fmt\"\n\nfunc F() { fmt.Printf(\"%d\", \"x\") }\n"
)

// buildOf runs the build step over a push of files onto a base that already holds the root go.mod, and returns the
// step's exit code and line.
func buildOf(t *testing.T, files map[string]string) (int, string) {
	t.Helper()
	return buildIn(t, t.TempDir(), files)
}

// buildIn is buildOf in the empty folder dir, so a test can read the tree the step leaves.
func buildIn(t *testing.T, dir string, files map[string]string) (int, string) {
	t.Helper()
	gittest.Init(t, dir, "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/root\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "go.mod")
	git(t, dir, "commit", "-q", "-m", "base")
	base := git(t, dir, "rev-parse", "HEAD")
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
	}
	git(t, dir, "commit", "-q", "-m", "change")
	return configRunner(t, dir).build([]span{{base: base, head: git(t, dir, "rev-parse", "HEAD")}}, "", "")
}

// A change to a nested module's .go file (a folder with a go.mod of its own, which is no package of the root
// module) is built and vetted in that module, and the step's line names the module by path.
//
// What it costs when this fails: no change to a nested module can be pushed through the hook.
func TestANestedModulesGoFileIsBuiltInItsOwnModule(t *testing.T) {
	code, msg := buildOf(t, map[string]string{
		"tools/gate/go.mod": "module example.com/gate\n\ngo 1.21\n",
		"tools/gate/p/p.go": soundGo,
	})
	if code != exitOK || msg != ", go build and go vet of 1 packages in modules tools/gate" {
		t.Errorf("exit %d, line %q", code, msg)
	}
}

// A vet error in a nested module is refused, and the refusal names the module.
//
// What it costs when this fails: a nested module's code goes unchecked, or the refusal does not say where.
func TestAVetErrorInANestedModuleIsRefusedAndNamesTheModule(t *testing.T) {
	code, msg := buildOf(t, map[string]string{
		"tools/gate/go.mod": "module example.com/gate\n\ngo 1.21\n",
		"tools/gate/p/p.go": vetGo,
	})
	if code != exitRefused || !strings.HasPrefix(msg, "go vet refused in module tools/gate:\n") {
		t.Errorf("exit %d, reason %q", code, msg)
	}
}

// A change in the root module is built in the root as before: a sound one passes with the root named, a vet error
// is refused with no module named.
//
// What it costs when this fails: the root module's push behaves differently from before.
func TestARootModuleChangeIsBuiltAsBefore(t *testing.T) {
	root := map[string]string{"go.mod": "module example.com/root\n\ngo 1.21\n", "p/p.go": soundGo}
	if code, msg := buildOf(t, root); code != exitOK || msg != ", go build and go vet of 1 packages in modules ." {
		t.Errorf("sound: exit %d, line %q", code, msg)
	}
	root["p/p.go"] = vetGo
	if code, msg := buildOf(t, root); code != exitRefused || !strings.HasPrefix(msg, "go vet refused:\n") {
		t.Errorf("vet error: exit %d, reason %q", code, msg)
	}
}

// A root change and a nested change in one push build both modules, and a fault in the nested one is found even
// when the root's change is sound.
//
// What it costs when this fails: one of the two goes unchecked.
func TestARootAndANestedChangeInOnePushBuildBoth(t *testing.T) {
	files := map[string]string{
		"p/p.go":            soundGo,
		"tools/gate/go.mod": "module example.com/gate\n\ngo 1.21\n",
		"tools/gate/p/p.go": soundGo,
	}
	if code, msg := buildOf(t, files); code != exitOK || msg != ", go build and go vet of 2 packages in modules ., tools/gate" {
		t.Errorf("exit %d, line %q", code, msg)
	}
	files["tools/gate/p/p.go"] = vetGo
	if code, msg := buildOf(t, files); code != exitRefused || !strings.Contains(msg, "refused in module tools/gate") {
		t.Errorf("exit %d, reason %q", code, msg)
	}
}

const (
	soundTest = "package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { t.Log(1) }\n"
	vetTest   = "package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { t.Logf(\"%d\", \"x\") }\n"
)

// A folder of only _test.go files, at a module's root, is vetted and not built: go build refuses a folder with no
// non-test file, and a sound one passes, in the top module and in a nested one.
//
// What it costs when this fails: a library whose root holds only tests (an external test package) can never push.
func TestATestOnlyFolderAtAModulesRootIsVettedNotBuilt(t *testing.T) {
	for _, mod := range []string{"", "tools/gate/"} {
		files := map[string]string{mod + "p_test.go": soundTest}
		if mod != "" {
			files[mod+"go.mod"] = "module example.com/gate\n\ngo 1.21\n"
		}
		want := ", go build and go vet of 1 packages in modules ."
		if mod != "" {
			want = ", go build and go vet of 1 packages in modules tools/gate"
		}
		if code, msg := buildOf(t, files); code != exitOK || msg != want {
			t.Errorf("%q sound: exit %d, line %q", mod, code, msg)
		}
	}
}

// A vet error in a _test.go file of a test-only folder is refused.
//
// What it costs when this fails: a test-only folder goes unchecked.
func TestAVetErrorInATestOnlyFolderIsRefused(t *testing.T) {
	code, msg := buildOf(t, map[string]string{"p_test.go": vetTest})
	if code != exitRefused || !strings.HasPrefix(msg, "go vet refused:\n") {
		t.Errorf("exit %d, reason %q", code, msg)
	}
}

// A folder whose every file build constraints leave out on this system is left out of the step, where go build
// and go vet both refuse it.
//
// What it costs when this fails: a push that changes a Windows-only file is refused on any other system.
func TestAFolderLeftOutByBuildConstraintsIsNotBuilt(t *testing.T) {
	// A tag no system sets leaves the file out everywhere, as a Windows-only file is on any other system.
	other := "neverset"
	code, msg := buildOf(t, map[string]string{"w/w.go": "//go:build " + other + "\n\n" + soundGo})
	if code != exitOK || msg != ", no Go package changed" {
		t.Errorf("exit %d, line %q", code, msg)
	}
}

const mainGo = "package main\n\nfunc main() {}\n"

// A change that builds one main package alone, a folder or the whole of a module, leaves the tree as it found it and
// its own temporary folder removed.
//
// What it costs when this fails: a push leaves a program's binary in the pushed worktree.
func TestOneMainPackageLeavesNoBinary(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a changed folder":    {"cmd/tool/main.go": mainGo},
		"a whole module":      {"go.mod": "module example.com/root\n\ngo 1.22\n", "cmd/tool/main.go": mainGo},
		"a nested module":     {"tools/gate/go.mod": "module example.com/gate\n\ngo 1.21\n", "tools/gate/main.go": mainGo},
		"a taken binary name": {"go.mod": "module example.com/root\n\ngo 1.22\n", "cmd/tool/main.go": mainGo, "tool/notes.txt": "x\n", "tool.exe/notes.txt": "x\n"},
	} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			dir := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			t.Setenv("TMP", tmp)
			code, msg := buildIn(t, dir, files)
			if code != exitOK {
				t.Fatalf("exit %d, line %q", code, msg)
			}
			if got := git(t, dir, "status", "--porcelain", "--untracked-files=all"); got != "" {
				t.Errorf("the step changed the tree:\n%s", got)
			}
			left, err := filepath.Glob(filepath.Join(tmp, "hatch-leak-build-*"))
			if err != nil || len(left) != 0 {
				t.Errorf("temporary folders left: %v, %v", left, err)
			}
		})
	}
}

// A folder whose only Go file go cannot parse (here a bad package clause) is still built and refused with go's own text:
// go list counts such a file in GoFiles as well as InvalidGoFiles, so filesOf sees it as source.
//
// What it costs when this fails: a syntax error in a new folder passes the build step.
func TestAFolderOfOnlyAMalformedFileIsRefused(t *testing.T) {
	code, msg := buildOf(t, map[string]string{"bad/bad.go": "pakage bad\n"})
	if code != exitRefused || !strings.HasPrefix(msg, "go build refused:\n") {
		t.Errorf("exit %d, reason %q", code, msg)
	}
}
