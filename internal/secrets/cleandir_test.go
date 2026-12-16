package secrets

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/testgit"
)

// recordDir is what the stand-in for gitleaks sees of the folder it is told to scan and of its own environment,
// one "key=value" a line, so a row reads it after the run (the folder is gone by then). A value with lines in it has
// them joined with "|".
func recordDir(args []string) string {
	var b strings.Builder
	put := func(k, v string) { b.WriteString(k + "=" + strings.ReplaceAll(strings.TrimSpace(v), "\n", "|") + "\n") }
	cwd, _ := os.Getwd()
	put("cwd", cwd)
	dir := args[len(args)-1]
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, dir)
	}
	put("dir", dir)
	for _, n := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_NO_LAZY_FETCH", "GIT_NO_REPLACE_OBJECTS", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM", "GIT_ATTR_NOSYSTEM", "GIT_ATTR_SOURCE", "GIT_ALLOW_PROTOCOL", "HOME", "XDG_CONFIG_HOME"} {
		put("env."+n, os.Getenv(n))
	}
	if n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT")); err == nil {
		for i := range n {
			put("gitconfig", os.Getenv("GIT_CONFIG_KEY_"+strconv.Itoa(i))+"="+os.Getenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i)))
		}
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // G304: the folder this run was told to scan
		if err != nil {
			return "<none>"
		}
		return string(data)
	}
	put("config", read("config"))
	put("alternates", read("objects/info/alternates"))
	put("shallow", read("shallow"))
	put("gitleaksignore", read(".gitleaksignore"))
	put("gitleakstoml", read(".gitleaks.toml"))
	names := func(sub string) string {
		var out []string
		_ = filepath.WalkDir(filepath.Join(dir, sub), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				out = append(out, filepath.ToSlash(rel))
			}
			return nil
		})
		slices.Sort(out)
		return strings.Join(out, "\n")
	}
	put("hooks", names("hooks"))
	put("info", names("info"))
	put("refs", names("refs"))
	put("packed", read("packed-refs"))
	return b.String()
}

// seen is what recordDir wrote, as key to its values in order.
func seen(t *testing.T, path string) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(path + ".dir")
	if err != nil {
		t.Fatalf("the stand-in recorded no folder: %v", err)
	}
	out := map[string][]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		k, v, _ := strings.Cut(l, "=")
		out[k] = append(out[k], v)
	}
	return out
}

// cleanRun runs the scan with the stand-in on dir in the mode args name, and is what the stand-in saw.
func cleanRun(t *testing.T, dir string, args ...string) map[string][]string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "argv")
	full := append([]string{"--gitleaks", self(t), "--config", config(t, "record "+path), "--dir", dir}, args...)
	if code, _, errb := runSecrets(t, full...); code != 0 {
		t.Fatalf("%v: want green, got exit %d:\n%s", args, code, errb)
	}
	return seen(t, path)
}

// One row of each mode: a repository with a hostile history, so each mode has something to read.
func cleanModes(t *testing.T) (dir string, modes map[string][]string) {
	t.Helper()
	dir = repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	write(t, dir, "c.txt", "three\n")
	gitT(t, dir, "add", "c.txt")
	write(t, dir, "d.txt", "four\n")
	return dir, map[string][]string{
		"a range": {"--range", "HEAD~1..HEAD"},
		"a ref":   {"--ref", "HEAD~1"},
		"staged":  {"--staged"},
		"tree":    {"--tree"},
		"all":     {"--all"},
	}
}

// Each mode scans a GIT_DIR hatch made for the run: a bare folder outside the work tree whose config holds git's own
// bare keys and nothing else, with no hook, no info file, no shallow file and no file of the work tree, whose
// objects are the repository's through alternates, and which is gone when the run ends. gitleaks is run in it and is
// told to read it, so no setting of the repository, the account or the system reaches the log it reads.
//
// What it costs when this fails: a repository's own config, attributes, hooks or .gitleaksignore are read by the
// scan, and each round of review finds a few more of them.
func TestEachModeScansAGitDirOfItsOwn(t *testing.T) {
	t.Parallel()
	_, all := cleanModes(t)
	for name := range all {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, modes := cleanModes(t)
			dir, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			// Hostile things of the repository, none of which a clean dir carries.
			gitT(t, dir, "config", "core.hooksPath", filepath.Join(dir, "hooks"))
			gitT(t, dir, "config", "diff.external", "false")
			write(t, dir, ".gitattributes", "* -diff\n")
			mkdir(t, dir, ".git/hooks")
			write(t, dir, ".git/hooks/post-index-change", "#!/bin/sh\nexit 0\n")
			write(t, dir, ".git/info/exclude", "x\n")
			got := cleanRun(t, dir, modes[name]...)
			scanned := got["dir"][0]
			if rel, err := filepath.Rel(dir, scanned); err == nil && !strings.HasPrefix(rel, "..") {
				t.Errorf("gitleaks was told to read %s, which is in the work tree %s", scanned, dir)
			}
			if got["cwd"][0] == dir || strings.HasPrefix(got["cwd"][0], dir+string(filepath.Separator)) {
				t.Errorf("gitleaks ran in %s, in the work tree", got["cwd"][0])
			}
			if got["env.GIT_DIR"][0] != scanned {
				t.Errorf("GIT_DIR is %q, want the folder it reads, %q", got["env.GIT_DIR"][0], scanned)
			}
			for _, k := range []string{"env.GIT_WORK_TREE", "env.HOME", "env.XDG_CONFIG_HOME"} {
				if got[k][0] != "" {
					t.Errorf("%s = %q, want unset", k, got[k][0])
				}
			}
			cfg := got["config"][0]
			for _, bad := range []string{"hooksPath", "external", "remote", "partialclone", "submodule", "alias", "include"} {
				if strings.Contains(cfg, bad) {
					t.Errorf("the config of the clean dir names %s: %s", bad, cfg)
				}
			}
			if !strings.Contains(cfg, "bare = true") {
				t.Errorf("the clean dir is not bare: %s", cfg)
			}
			for _, k := range []string{"hooks", "info", "shallow", "gitleaksignore", "gitleakstoml"} {
				if v := got[k][0]; v != "" && v != "<none>" {
					t.Errorf("the clean dir holds %s: %q", k, v)
				}
			}
			objects, err := filepath.EvalSymlinks(filepath.Join(dir, ".git", "objects"))
			if err != nil {
				t.Fatal(err)
			}
			if alt, _ := filepath.EvalSymlinks(got["alternates"][0]); !strings.EqualFold(filepath.ToSlash(alt), filepath.ToSlash(objects)) {
				t.Errorf("alternates = %q, want the repository's objects %q", alt, objects)
			}
			if _, err := os.Stat(scanned); err == nil {
				t.Errorf("the clean dir %s is still there after the run", scanned)
			}
		})
	}
}

// Every git of the scan and gitleaks's own run with the holds a clean dir cannot make for them: no lazy fetch, no
// replace object, no allowed protocol, no global or system config or attributes, the empty tree's attributes, and
// neither a commit graph nor a multi-pack index read through alternates.
//
// What it costs when this fails: a partial clone fetches from the network in a scan, a forged commit graph or
// multi-pack index gives a commit another history, or an account's attributes hide a file.
func TestTheCleanDirsEnvironmentHoldsWhatItCannotMake(t *testing.T) {
	t.Parallel()
	dir, _ := cleanModes(t)
	got := cleanRun(t, dir, "--range", "HEAD~1..HEAD")
	want := map[string]string{
		"env.GIT_NO_LAZY_FETCH":      "1",
		"env.GIT_NO_REPLACE_OBJECTS": "1",
		"env.GIT_CONFIG_NOSYSTEM":    "1",
		"env.GIT_ATTR_NOSYSTEM":      "1",
		"env.GIT_CONFIG_GLOBAL":      os.DevNull,
		"env.GIT_ALLOW_PROTOCOL":     "-",
	}
	for k, v := range want {
		if got[k][0] != v {
			t.Errorf("%s = %q, want %q", k, got[k][0], v)
		}
	}
	if a := got["env.GIT_ATTR_SOURCE"][0]; a == "" {
		t.Errorf("GIT_ATTR_SOURCE is not set: the empty tree's attributes are not named")
	}
	for _, kv := range []string{"core.commitGraph=false", "core.multiPackIndex=false", "core.fsmonitor=false", "protocol.allow=never"} {
		if !slices.Contains(got["gitconfig"], kv) {
			t.Errorf("gitleaks's git is not given %s: %q", kv, got["gitconfig"])
		}
	}
}

// --all reads the refs the repository has, and only those that are history: a heads, tags and remotes ref, HEAD
// where it is detached, and no replace ref. A replace ref made in the repository does not reach the clean dir.
//
// What it costs when this fails: a replace ref gives a commit other text than the one the repository holds, or a
// ref goes unread.
func TestTheCleanDirHoldsTheRefsOfAllAndNoReplaceRef(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	first := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD~1"))
	second := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	gitT(t, dir, "tag", "v1", first)
	gitT(t, dir, "branch", "side", first)
	gitT(t, dir, "replace", second, first)
	got := cleanRun(t, dir, "--all")
	refs := strings.Join(got["refs"], "|") + "|" + strings.Join(got["packed"], "|")
	for _, name := range []string{"refs/heads/main", "refs/heads/side", "refs/tags/v1"} {
		if !strings.Contains(refs, name) {
			t.Errorf("the clean dir holds no %s: %s", name, refs)
		}
	}
	if strings.Contains(refs, "refs/replace") {
		t.Errorf("the clean dir holds a replace ref: %s", refs)
	}
}

// A repository of sha256 is read through a clean dir of sha256: the config names the format, and the scan is
// green. A sha1 dir over it is an error git gives, never a scan of nothing.
//
// What it costs when this fails: a sha256 repository is refused by every scan, or read as empty.
func TestACleanDirHasTheObjectFormatOfTheRepository(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if res := testgit.Run(t, dir, "init", "-q", "--object-format=sha256", "-b", "main"); res.Code != 0 {
		t.Skipf("this git has no sha256 repository: %s", res.Stderr)
	}
	write(t, dir, "a.txt", "one\n")
	gitT(t, dir, "add", "a.txt")
	gitT(t, dir, "commit", "-q", "-m", "c0")
	got := cleanRun(t, dir, "--ref", "HEAD")
	if cfg := got["config"][0]; !strings.Contains(cfg, "objectformat = sha256") {
		t.Errorf("the clean dir's config does not name sha256: %s", cfg)
	}
}

// A commit graph of the repository that git cannot read does not stop the scan or hide a secret: the real gitleaks
// finds a planted token in a repository whose commit-graph file is cut short, in the history and in a range.
//
// What it costs when this fails: a forged or damaged commit-graph file of the repository changes which commits the
// scan reads, or fails a scan that has nothing wrong with its history.
func TestACutShortCommitGraphChangesNothingTheScanReads(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "secret", map[string]string{"k1.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
	commit(t, dir, "top", map[string]string{"b.txt": "two\n"})
	gitT(t, dir, "commit-graph", "write", "--reachable")
	graph := filepath.Join(dir, ".git", "objects", "info", "commit-graph")
	if err := os.Chmod(graph, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(graph, 20); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{"the history": {"--all"}, "a range": {"--range", base + "..HEAD"}, "a ref": {"--ref", "HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%s: want red for k1.txt, got exit %d:\n%s%s", name, code, out, errb)
		}
	}
}

// A global attributes file of the account that turns the diff off for every file does not hide one: with HOME and
// XDG_CONFIG_HOME of the caller naming it, the real gitleaks finds the token in each mode.
//
// What it costs when this fails: the account's own attributes make a scan green on a secret.
func TestAnAccountsAttributesHideNoFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the account's folders are not HOME and XDG_CONFIG_HOME on Windows")
	}
	bin := realGitleaks(t)
	home := t.TempDir()
	mkdir(t, home, ".config/git")
	write(t, home, ".config/git/attributes", "* -diff\n")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "secret", map[string]string{"k1.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
	for name, args := range map[string][]string{"the history": {"--all"}, "a range": {"--range", base + "..HEAD"}, "a ref": {"--ref", "HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%s: want red for k1.txt, got exit %d:\n%s%s", name, code, out, errb)
		}
	}
}

func mkdir(t *testing.T, root, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(rel)), 0o700); err != nil {
		t.Fatal(err)
	}
}
