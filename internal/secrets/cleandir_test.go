package secrets

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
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
		data, err := os.ReadFile(filepath.Join(dir, name))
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
	list := exec.CommandContext(context.Background(), "git", "--no-replace-objects", "rev-list", "--all")
	list.Dir = dir
	listed, _ := list.Output()
	put("revlist", string(listed))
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
	for l := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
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

// --all reads the refs the repository has: a heads, tags and remotes ref, a replace ref as one more tip, and HEAD
// where it is detached. A replace ref made in the repository does not replace anything in the clean dir.
//
// What it costs when this fails: a ref goes unread, or a replace ref gives a commit other text than the one the
// repository holds.
func TestTheCleanDirHoldsTheRefsOfAll(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	first := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD~1"))
	second := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD"))
	gitT(t, dir, "tag", "v1", first)
	gitT(t, dir, "branch", "side", first)
	gitT(t, dir, "replace", second, first)
	got := cleanRun(t, dir, "--all")
	refs := strings.Join(got["refs"], "|") + "|" + strings.Join(got["packed"], "|")
	for _, name := range []string{"refs/heads/main", "refs/heads/side", "refs/tags/v1", "refs/replace/" + second} {
		if !strings.Contains(refs, name) {
			t.Errorf("the clean dir holds no %s: %s", name, refs)
		}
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
		t.Fatalf("this git makes no sha256 repository (every git since 2.29 does): %s", res.Stderr)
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

// forgeGraph rewrites the commit-graph file at path so that the commit child names parent as its only parent: git
// reads a commit's parents from that file before the commit object, so a history walked through it skips every
// commit between them. The file is the format's version 1 with no generation data (git writes one with
// commitGraph.generationVersion=1); its checksum is not read when the file is loaded.
func forgeGraph(t *testing.T, path, child, parent string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	chunks := int(b[6])
	var oidl, cdat, n int
	for i := range chunks {
		e := b[8+12*i:]
		off := int(binary.BigEndian.Uint64(e[4:12]))
		switch string(e[:4]) {
		case "OIDL":
			oidl = off
			n = (int(binary.BigEndian.Uint64(b[8+12*(i+1)+4:])) - off) / 20
		case "CDAT":
			cdat = off
		}
	}
	if oidl == 0 || cdat == 0 {
		t.Fatalf("the commit-graph has no OIDL and CDAT chunks")
	}
	index := func(id string) int {
		raw, err := hex.DecodeString(id)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < n; i++ {
			if string(b[oidl+20*i:oidl+20*i+len(raw)]) == string(raw) {
				return i
			}
		}
		t.Fatalf("the commit-graph does not list %s", id)
		return 0
	}
	binary.BigEndian.PutUint32(b[cdat+36*index(child)+20:], uint32(index(parent)))
	binary.BigEndian.PutUint32(b[cdat+36*index(child)+24:], 0x70000000)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A repository whose commit-graph says the top commit's parent is the base, leaving out the commit between them that
// adds a token, is scanned in full all the same: the clean dir holds no commit-graph and git is told to read none, so
// every history the scan walks is the one in the commit objects. The row first shows the forgery works on the
// repository's own git (the walk through it skips the commit).
//
// What it costs when this fails: a repository hides a commit from the scan with one file in .git, and the scan is green.
func TestAForgedCommitGraphHidesNoCommitFromTheScan(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "secret", map[string]string{"k1.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
	gitT(t, dir, "rm", "-q", "k1.txt")
	gitT(t, dir, "commit", "-q", "-m", "remove")
	commit(t, dir, "top", map[string]string{"b.txt": "two\n"})
	top := strings.TrimSpace(revParse(t, dir))
	gitT(t, dir, "-c", "commitGraph.generationVersion=1", "commit-graph", "write", "--reachable")
	graph := filepath.Join(dir, ".git", "objects", "info", "commit-graph")
	if err := os.Chmod(graph, 0o600); err != nil {
		t.Fatal(err)
	}
	forgeGraph(t, graph, top, base)
	if n := strings.TrimSpace(testgit.Out(t, dir, "rev-list", "--count", "HEAD")); n != "2" {
		t.Fatalf("the forged commit-graph does not hide the commit from git (%s commits walked): the row shows nothing", n)
	}
	// A bare folder of the same kind as the clean dir, with the repository's objects as its alternates, is fooled
	// as well when git is let read the graph: the setting is what holds, not the folder's lack of the file.
	bare := t.TempDir()
	testgit.Out(t, bare, "init", "--quiet", "--bare", "--template=")
	if err := os.WriteFile(filepath.Join(bare, "objects", "info", "alternates"), []byte(filepath.ToSlash(filepath.Join(dir, ".git", "objects"))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testgit.Out(t, bare, "update-ref", "refs/heads/main", top)
	if n := strings.TrimSpace(testgit.Out(t, bare, "rev-list", "--count", "main")); n != "2" {
		t.Fatalf("an alternates store's forged commit-graph does not fool a bare folder (%s commits walked): the row shows nothing", n)
	}
	if n := strings.TrimSpace(testgit.Out(t, bare, "-c", "core.commitGraph=false", "rev-list", "--count", "main")); n != "4" {
		t.Fatalf("core.commitGraph=false does not walk the commit objects (%s commits walked)", n)
	}
	for name, args := range map[string][]string{"the history": {"--all"}, "a range": {"--range", base + "..HEAD"}, "a ref": {"--ref", "HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%s: want red for k1.txt, got exit %d:\n%s%s", name, code, out, errb)
		}
	}
}

// A repository at a path with a space in it, on the drive a Windows temp folder is on, is read through its alternates
// file: the scan finds a token in its history in each mode. The row runs on every leg, the Windows one included.
//
// What it costs when this fails: the clean dir cannot name the repository's objects on a path git's alternates file
// reads badly, and the scan errors, or reads an empty history and is green.
func TestTheAlternatesNameARepositoryAtAPathWithASpace(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := filepath.Join(t.TempDir(), "a folder with spaces", "the repo")
	mkdir(t, dir, ".")
	gittest.Init(t, dir, "-b", "main")
	commit(t, dir, "base", map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "secret", map[string]string{"k1.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
	for name, args := range map[string][]string{"the history": {"--all"}, "a range": {"--range", base + "..HEAD"}, "a ref": {"--ref", "HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%s: want red for k1.txt, got exit %d:\n%s%s", name, code, out, errb)
		}
	}
}

// Where the runner can write the path git reads system attributes from (git var GIT_ATTR_SYSTEM), a file there that
// turns the diff off for every file hides none: the scan finds the token in each mode. Where it cannot, the
// environment row (GIT_ATTR_NOSYSTEM=1) is the hold, and this row writes nothing.
//
// What it costs when this fails: the system's own attributes make a scan green on a secret.
func TestASystemAttributesFileHidesNoFile(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	base := strings.TrimSpace(revParse(t, dir))
	commit(t, dir, "secret", map[string]string{"k1.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
	path := strings.TrimSpace(testgit.Out(t, dir, "var", "GIT_ATTR_SYSTEM"))
	if path == "" || !filepath.IsAbs(path) {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	if _, err := f.WriteString("* -diff\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{"the history": {"--all"}, "a range": {"--range", base + "..HEAD"}, "a ref": {"--ref", "HEAD"}} {
		code, out, errb := runSecrets(t, append([]string{"--gitleaks", bin, "--dir", dir}, args...)...)
		if code != 1 || !strings.Contains(out+errb, "k1.txt") {
			t.Errorf("%s: want red for k1.txt, got exit %d:\n%s%s", name, code, out, errb)
		}
	}
}

// A token on the detached HEAD of a work tree other than the one scanned is in --all's history: git's log of --all
// reads the HEAD of every work tree, so the clean dir has each of them as a ref of its own.
//
// What it costs when this fails: a commit that only another work tree's HEAD reaches is never read, and the run is
// green over a token that the scan of the repository itself finds.
func TestAnotherWorkTreesHeadIsInTheHistoryOfAll(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	secret := func() map[string]string {
		return map[string]string{"k2.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"}
	}
	for name, onLinked := range map[string]bool{"a linked work tree's HEAD, scanned from the main one": true, "the main work tree's HEAD, scanned from a linked one": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "one\n"})
			linked := filepath.Join(t.TempDir(), "linked")
			gitT(t, dir, "worktree", "add", "--quiet", "--detach", linked)
			scan := dir
			if onLinked {
				commit(t, linked, "secret", secret())
			} else {
				gitT(t, dir, "checkout", "--quiet", "--detach")
				commit(t, dir, "secret", secret())
				scan = linked
			}
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", scan, "--all")
			if code != 1 || !strings.Contains(out+errb, "k2.txt") {
				t.Errorf("want red for k2.txt, got exit %d:\n%s%s", code, out, errb)
			}
		})
	}
}

// bareMain makes a repository whose main work tree git calls bare, in the two ways one is: a bare repository with
// linked work trees, and an ordinary one with core.bare set. Its HEAD is detached on a commit no ref reaches, which
// holds files; it returns a linked work tree to scan from.
func bareMain(t *testing.T, layout string, files map[string]string) (linked string) {
	t.Helper()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	gitDir := dir
	if layout == "a bare repository" {
		gitDir = filepath.Join(t.TempDir(), "main.git")
		gitT(t, dir, "clone", "--quiet", "--bare", dir, gitDir)
	}
	linked = filepath.Join(t.TempDir(), "linked")
	gitT(t, gitDir, "worktree", "add", "--quiet", "--detach", linked)
	other := filepath.Join(t.TempDir(), "other")
	gitT(t, gitDir, "worktree", "add", "--quiet", "--detach", other)
	commit(t, other, "secret", files)
	tip := strings.TrimSpace(revParse(t, other))
	gitT(t, gitDir, "worktree", "remove", "--force", other)
	gitT(t, gitDir, "update-ref", "--no-deref", "HEAD", tip)
	if layout != "a bare repository" {
		gitT(t, dir, "config", "core.bare", "true")
	}
	if out := testgit.Out(t, linked, "log", "--all", "--format=%H"); !strings.Contains(out, tip) {
		t.Fatalf("git's own log of --all, from the linked work tree, does not list the commit the main HEAD names: %s", out)
	}
	return linked
}

// A token on the detached HEAD of a main work tree that git calls bare is in --all's history, scanned from a linked
// work tree: the work tree list prints no HEAD for a bare entry, so the dir reads the common directory's HEAD itself.
//
// What it costs when this fails: a bare repository with linked work trees, a common layout, or one key of an
// ordinary repository's config, turns a red scan green.
func TestABareMainWorkTreesHeadIsInTheHistoryOfAllFromALinkedOne(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	for _, layout := range []string{"a bare repository", "core.bare set on an ordinary one"} {
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			linked := bareMain(t, layout, map[string]string{"k6.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", linked, "--all")
			if code != 1 || !strings.Contains(out+errb, "k6.txt") {
				t.Errorf("want red for k6.txt, got exit %d:\n%s%s", code, out, errb)
			}
		})
	}
}

// The commits the clean dir's --all lists are the repository's own, from a linked work tree, where the main work tree
// is bare and its HEAD is detached.
//
// What it costs when this fails: the bare layout leaves a commit out of the clean dir that git's --all lists.
func TestTheCleanDirListsTheCommitsOfAllWhereTheMainWorkTreeIsBare(t *testing.T) {
	t.Parallel()
	for _, layout := range []string{"a bare repository", "core.bare set on an ordinary one"} {
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			linked := bareMain(t, layout, map[string]string{"k7.txt": "x\n"})
			want := strings.Fields(testgit.Out(t, linked, "--no-replace-objects", "rev-list", "--all"))
			slices.Sort(want)
			got := strings.Split(cleanRun(t, linked, "--all")["revlist"][0], "|")
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("the clean dir lists\n%s\nwhere the repository lists\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// A bare main whose HEAD names no commit: a HEAD that is a branch not yet born is no commit to scan, and the scan
// goes on green; a HEAD of any other kind that names no commit (a detached one on an object the repository lacks) is
// red by its name, as the base is, and never a green over a HEAD that was not read.
//
// What it costs when this fails: a bare repository whose HEAD names a missing object scans green from a linked work
// tree, or a repository with an unborn branch is refused.
func TestABareMainWorkTreesHeadThatNamesNoCommit(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	setup := func(t *testing.T) (gitDir, linked string) {
		t.Helper()
		dir := repo(t, map[string]string{"a.txt": "one\n"})
		gitDir = filepath.Join(t.TempDir(), "main.git")
		gitT(t, dir, "clone", "--quiet", "--bare", dir, gitDir)
		linked = filepath.Join(t.TempDir(), "linked")
		gitT(t, gitDir, "worktree", "add", "--quiet", "--detach", linked, "main")
		return gitDir, linked
	}
	t.Run("a HEAD detached on an object the repository lacks is red by name", func(t *testing.T) {
		t.Parallel()
		gitDir, linked := setup(t)
		if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(strings.Repeat("ab", 20)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", linked, "--all")
		if code != 1 || !strings.Contains(out+errb, "HEAD") {
			t.Errorf("want red naming HEAD, got exit %d:\n%s%s", code, out, errb)
		}
	})
	t.Run("a HEAD on a branch not yet born is skipped", func(t *testing.T) {
		t.Parallel()
		gitDir, linked := setup(t)
		gitT(t, gitDir, "symbolic-ref", "HEAD", "refs/heads/unborn")
		code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", linked, "--all")
		if code != 0 {
			t.Errorf("want green, got exit %d:\n%s%s", code, out, errb)
		}
	})
}

// A commit only a refs/replace/ ref reaches is in --all's history, as it is in a push of every ref: the clean dir
// holds the ref as a tip, where the replacing it could do stays off with GIT_NO_REPLACE_OBJECTS.
//
// What it costs when this fails: a token in a commit that a replace ref alone names is never read.
func TestACommitOnlyAReplaceRefReachesIsInTheHistoryOfAll(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	first := strings.TrimSpace(revParse(t, dir))
	gitT(t, dir, "switch", "--quiet", "-c", "side")
	commit(t, dir, "secret", map[string]string{"k4.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
	tip := strings.TrimSpace(revParse(t, dir))
	gitT(t, dir, "switch", "--quiet", "main")
	gitT(t, dir, "branch", "-q", "-D", "side")
	gitT(t, dir, "update-ref", "refs/replace/"+first, tip)
	if out := testgit.Out(t, dir, "--no-replace-objects", "log", "--all", "--format=%H"); !strings.Contains(out, tip) {
		t.Fatalf("git's own log of --all does not list the commit only the replace ref reaches: %s", out)
	}
	code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", dir, "--all")
	if code != 1 || !strings.Contains(out+errb, "k4.txt") {
		t.Errorf("want red for k4.txt, got exit %d:\n%s%s", code, out, errb)
	}
}

// The commits the clean dir's --all lists are the commits the repository's own --all lists, in a repository with a
// branch, a tag, a detached linked work tree, a detached HEAD and a replace ref.
//
// What it costs when this fails: a kind of ref that git's --all reads is left out of the clean dir, and what it
// names goes unscanned.
func TestTheCleanDirListsTheCommitsTheRepositoryListsForAll(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"}, map[string]string{"b.txt": "two\n"})
	first := strings.TrimSpace(testgit.Out(t, dir, "rev-parse", "HEAD~1"))
	gitT(t, dir, "tag", "v1", first)
	gitT(t, dir, "branch", "side", first)
	linked := filepath.Join(t.TempDir(), "linked")
	gitT(t, dir, "worktree", "add", "--quiet", "--detach", linked)
	commit(t, linked, "on the linked tree", map[string]string{"c.txt": "three\n"})
	gitT(t, dir, "switch", "--quiet", "-c", "gone")
	commit(t, dir, "on a branch to be gone", map[string]string{"d.txt": "four\n"})
	gone := strings.TrimSpace(revParse(t, dir))
	gitT(t, dir, "switch", "--quiet", "main")
	gitT(t, dir, "branch", "-q", "-D", "gone")
	gitT(t, dir, "update-ref", "refs/replace/"+first, gone)
	gitT(t, dir, "checkout", "--quiet", "--detach")
	commit(t, dir, "on the detached HEAD", map[string]string{"e.txt": "five\n"})
	want := strings.Fields(testgit.Out(t, dir, "--no-replace-objects", "rev-list", "--all"))
	slices.Sort(want)
	got := strings.Split(cleanRun(t, dir, "--all")["revlist"][0], "|")
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the clean dir lists\n%s\nwhere the repository lists\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A commit that only one kind of ref reaches is in --all's history, whichever kind: a notes ref, the stash, and the refs
// a work tree keeps of its own (a bisect ref and a refs/worktree ref, read from that work tree). Each row plants a
// token in a commit no branch reaches, points one ref of the kind at it, and scans.
//
// What it costs when this fails: a token in what a notes ref, the stash or a work tree's own ref holds is never read,
// and the run is green where the log of every ref finds it.
func TestACommitOnlyOneKindOfRefReachesIsInTheHistoryOfAll(t *testing.T) {
	t.Parallel()
	bin := realGitleaks(t)
	for _, k := range []struct {
		name, ref string
		linked    bool
	}{
		{"a notes ref", "refs/notes/review", false},
		{"the stash", "refs/stash", false},
		{"a bisect ref of a work tree", "refs/bisect/bad", true},
		{"a refs/worktree ref of a work tree", "refs/worktree/mine", true},
	} {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"a.txt": "one\n"})
			gitT(t, dir, "switch", "--quiet", "-c", "side")
			commit(t, dir, "secret", map[string]string{"k5.txt": "token = ghp_" + plant(t) + plant(t)[:12] + "\n"})
			tip := strings.TrimSpace(revParse(t, dir))
			gitT(t, dir, "switch", "--quiet", "main")
			gitT(t, dir, "branch", "-q", "-D", "side")
			scan := dir
			if k.linked {
				scan = filepath.Join(t.TempDir(), "linked")
				gitT(t, dir, "worktree", "add", "--quiet", "--detach", scan)
			}
			gitT(t, scan, "update-ref", k.ref, tip)
			if out := testgit.Out(t, scan, "rev-list", "--all"); !strings.Contains(out, tip) {
				t.Fatalf("git's own rev-list --all does not list the commit %s reaches: %s", k.ref, out)
			}
			code, out, errb := runSecrets(t, "--gitleaks", bin, "--dir", scan, "--all")
			if code != 1 || !strings.Contains(out+errb, "k5.txt") {
				t.Errorf("want red for k5.txt, got exit %d:\n%s%s", code, out, errb)
			}
		})
	}
}

// The commits the clean dir's --all lists are the repository's, from a linked work tree that has refs of its own and in
// a repository that has a notes ref and a stash.
//
// What it costs when this fails: a kind of ref that git's --all reads is left out of the clean dir.
func TestTheCleanDirListsTheCommitsOfAllWithNotesStashAndAWorkTreesOwnRefs(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"a.txt": "one\n"})
	linked := filepath.Join(t.TempDir(), "linked")
	gitT(t, dir, "worktree", "add", "--quiet", "--detach", linked)
	for _, ref := range []string{"refs/notes/review", "refs/stash"} {
		gitT(t, dir, "switch", "--quiet", "-c", "tmp")
		commit(t, dir, ref, map[string]string{"n-" + strconv.Itoa(len(ref)) + ".txt": "x\n"})
		gitT(t, dir, "update-ref", ref, strings.TrimSpace(revParse(t, dir)))
		gitT(t, dir, "switch", "--quiet", "main")
		gitT(t, dir, "branch", "-q", "-D", "tmp")
	}
	for _, ref := range []string{"refs/bisect/bad", "refs/worktree/mine"} {
		commit(t, linked, ref, map[string]string{"w-" + strconv.Itoa(len(ref)) + ".txt": "y\n"})
		gitT(t, linked, "update-ref", ref, "HEAD")
	}
	for name, scan := range map[string]string{"from the main work tree": dir, "from a linked one": linked} {
		want := strings.Fields(testgit.Out(t, scan, "--no-replace-objects", "rev-list", "--all"))
		slices.Sort(want)
		got := strings.Split(cleanRun(t, scan, "--all")["revlist"][0], "|")
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: the clean dir lists\n%s\nwhere the repository lists\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}
