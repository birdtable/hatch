package hook

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"
	"github.com/birdtable/hatch/internal/gitrun"
	"github.com/birdtable/hatch/internal/gittest"
	"golang.org/x/mod/sumdb/dirhash"
)

// fixture is a module proxy of a folder holding the hatch module at one version, and the go.sum lines that pin it.
type fixture struct {
	proxy string // GOPROXY=
	sum   string // go.sum text
}

// The fixture is the real module path at v0.99.x, which no release has: the pinned build puts it in the caller's real
// module cache, and a v0.99.x that ever ships would fail closed here, by checksum, until that cache entry is cleaned.
// hatchProxy writes a file proxy that serves github.com/birdtable/hatch at version, whose cmd/hatch prints who. The
// versions the tests use are v0.99.*, which no release has, so the caller's module cache never holds another.
func hatchProxy(t *testing.T, version, who string) fixture {
	t.Helper()
	dir := t.TempDir()
	at := filepath.Join(dir, "github.com", "birdtable", "hatch", "@v")
	must(t, os.MkdirAll(at, 0o755))
	mod := "module github.com/birdtable/hatch\n\ngo 1.21\n"
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	prefix := "github.com/birdtable/hatch@" + version + "/"
	for name, body := range map[string]string{
		"go.mod":            mod,
		"cmd/hatch/main.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hatch of " + who + "\") }\n",
	} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: prefix + name, Method: zip.Deflate, Modified: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
		must(t, err)
		_, err = io.WriteString(w, body)
		must(t, err)
	}
	must(t, zw.Close())
	zipFile := filepath.Join(at, version+".zip")
	for name, body := range map[string][]byte{
		version + ".info": []byte(`{"Version":"` + version + `","Time":"2026-01-01T00:00:00Z"}`),
		version + ".mod":  []byte(mod),
		"list":            []byte(version + "\n"),
		version + ".zip":  zbuf.Bytes(),
	} {
		must(t, os.WriteFile(filepath.Join(at, name), body, 0o644))
	}
	zh, err := dirhash.HashZip(zipFile, dirhash.Hash1)
	must(t, err)
	mh, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(mod)), nil })
	must(t, err)
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return fixture{
		proxy: "file://" + p,
		sum:   fmt.Sprintf("github.com/birdtable/hatch %s %s\ngithub.com/birdtable/hatch %s/go.mod %s\n", version, zh, version, mh),
	}
}

// pinMod is a library's tools/hatch.mod that requires hatch at version.
func pinMod(version string) string {
	return "module armlib/tools\n\ngo 1.21\n\nrequire github.com/birdtable/hatch " + version + "\n"
}

// libTree is a library-shaped clone: hooks committed as programs, tools/hatch.mod and tools/hatch.sum pinning hatch at
// the fixture's version, and no cmd/hatch. origin/main is at its commit.
func libTree(t *testing.T, version string, fx fixture) string {
	t.Helper()
	top := t.TempDir()
	gittest.Init(t, top, "-b", "main")
	putHook(t, top, "pre-commit", mainPreCommit)
	putHook(t, top, "pre-push", mainPrePush)
	put(t, top, "tools/hatch.mod", pinMod(version))
	put(t, top, "tools/hatch.sum", fx.sum)
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/pre-commit", "hooks/pre-push")
	gitT(t, top, "commit", "-q", "-m", "library")
	fetched(t, top)
	return top
}

// libEnv is the caller's environment with the proxy the fixture serves, and no private module, which go would fetch
// from its source and not the proxy: the person's own GOPRIVATE is not the test's.
func libEnv(fx fixture) []string {
	return setEnv(baseEnv(), "GOPROXY="+fx.proxy, "GOPRIVATE=example.invalid", "GONOPROXY=example.invalid", "GONOSUMDB=example.invalid")
}

// setEnv is env with each name=value set and any earlier value of that name gone: a job that sets GOPROXY itself, as
// CI does, is not what the test asks go for, and go reads the first entry of a name.
func setEnv(env []string, set ...string) []string {
	names := make(map[string]bool)
	for _, kv := range set {
		k, _, _ := strings.Cut(kv, "=")
		names[strings.ToUpper(k)] = true
	}
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return names[strings.ToUpper(k)]
	})
	return append(out, set...)
}

// withPath is the caller's environment with PATH holding dirs alone.
func withPath(dirs ...string) []string {
	return setEnv(baseEnv(), "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}

// hatchSays is what the installed program of top prints.
func hatchSays(t *testing.T, top string) string {
	t.Helper()
	res, err := proc.Run(t.Context(), proc.Cmd{Path: filepath.Join(installedOf(t, top), binaryName()), Dir: top, Env: os.Environ(), Timeout: time.Minute, MaxOutput: 1 << 16, Drain: proc.DefaultDrain})
	if err != nil || res.Code != 0 {
		t.Fatalf("the installed hatch: %v, exit %d\n%s", err, res.Code, res.Stderr)
	}
	return strings.TrimSpace(string(res.Stdout))
}

// sha is the hex sha256 of body.
func sha(body string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(body))) }

// TestArmBuildsTheHatchALibraryPinsAndArmedNamesIt: in a clone with no cmd/hatch, arm builds the hatch tools/hatch.mod
// pins at origin/main, from that file and its sum file, and records both hashes and the version in hatch.pin, never
// hatch.sha; armed proves it and names the version and the hashes. A branch's own tools/hatch.mod in the work tree is
// never what is built.
func TestArmBuildsTheHatchALibraryPinsAndArmedNamesIt(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.1", "the pin")
	top := libTree(t, "v0.99.1", fx)
	other := hatchProxy(t, "v0.99.2", "the branch")
	put(t, top, "tools/hatch.mod", pinMod("v0.99.2"))
	put(t, top, "tools/hatch.sum", other.sum)
	if code, out := hookRun(t, top, libEnv(fx), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	if got := hatchSays(t, top); got != "hatch of the pin" {
		t.Errorf("the installed hatch says %q, want the ref's pin", got)
	}
	wantInstalled(t, top, pinName, "mod "+sha(pinMod("v0.99.1"))+" "+sha(fx.sum)+" v0.99.1\n")
	if exists(filepath.Join(installedOf(t, top), shaName)) {
		t.Error("a library's install holds hatch.sha, the record of a build of cmd/hatch")
	}
	code, out := hookRun(t, top, libEnv(fx), "", "armed")
	if code != exitDone {
		t.Fatalf("armed: exit %d:\n%s", code, out)
	}
	for _, want := range []string{"v0.99.1", sha(pinMod("v0.99.1")), sha(fx.sum), "tools/hatch.mod"} {
		if !strings.Contains(out, want) {
			t.Errorf("armed does not name %q:\n%s", want, out)
		}
	}
}

// TestArmedIsNotArmedOnceMainMovesThePinAndArmKeepsABuildOfTheSamePin: origin/main moving the pin makes armed exit 1 and
// arm builds the new one; origin/main moving a hook alone leaves the pin, and arm installs the new hook with the build it
// had, which no proxy is asked for.
func TestArmedIsNotArmedOnceMainMovesThePinAndArmKeepsABuildOfTheSamePin(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.3", "first")
	top := libTree(t, "v0.99.3", fx)
	if code, out := hookRun(t, top, libEnv(fx), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	// A hook moves, the pin does not: no build is needed, so the program is the one installed, which is marked here so a
	// build of the same bytes cannot pass for it.
	marked := append(mustRead(t, filepath.Join(installedOf(t, top), binaryName())), 0)
	must(t, os.WriteFile(filepath.Join(installedOf(t, top), binaryName()), marked, 0o755))
	putHook(t, top, "pre-push", mainPrePush+"# moved\n")
	commitAll(t, top, "hook")
	fetched(t, top)
	off := setEnv(baseEnv(), "GOPROXY=off")
	if code, out := hookRun(t, top, off, "", "arm"); code != exitDone {
		t.Fatalf("arm after a hook moved, with no proxy: exit %d:\n%s", code, out)
	}
	if got := hatchSays(t, top); got != "hatch of first" {
		t.Errorf("the kept hatch says %q", got)
	}
	if !bytes.Equal(mustRead(t, filepath.Join(installedOf(t, top), binaryName())), marked) {
		t.Error("arm rebuilt a hatch of a pin it already holds")
	}
	wantInstalled(t, top, "pre-push", mainPrePush+"# moved\n")
	// The pin moves to a version no run has fetched into the module cache, which no proxy serves.
	ghost := hatchProxy(t, "v0.99.40", "ghost")
	put(t, top, "tools/hatch.mod", pinMod("v0.99.40"))
	put(t, top, "tools/hatch.sum", ghost.sum)
	commitAll(t, top, "ghost pin")
	fetched(t, top)
	if code, out := hookRun(t, top, off, "", "armed"); code != exitNotArmed || !strings.Contains(out, pinName) {
		t.Errorf("armed with the pin moved: exit %d, want %d naming %s:\n%s", code, exitNotArmed, pinName, out)
	}
	if code, out := hookRun(t, top, off, "", "arm"); code != exitRefused {
		t.Errorf("arm of a new pin with no proxy: exit %d, want %d:\n%s", code, exitRefused, out)
	}
	if got := hatchSays(t, top); got != "hatch of first" {
		t.Errorf("a refused arm changed the install: %q", got)
	}
	next := hatchProxy(t, "v0.99.4", "second")
	put(t, top, "tools/hatch.mod", pinMod("v0.99.4"))
	put(t, top, "tools/hatch.sum", next.sum)
	commitAll(t, top, "pin")
	fetched(t, top)
	if code, out := hookRun(t, top, libEnv(next), "", "arm"); code != exitDone {
		t.Fatalf("arm of the new pin: exit %d:\n%s", code, out)
	}
	if got := hatchSays(t, top); got != "hatch of second" {
		t.Errorf("the installed hatch says %q, want the new pin's", got)
	}
	if code, out := hookRun(t, top, libEnv(next), "", "armed"); code != exitDone {
		t.Errorf("armed after the new pin: exit %d:\n%s", code, out)
	}
}

// TestArmedProvesThePinRecordIsTheHashesNow: armed answers not armed for a hatch.pin that is not the two files' hashes
// and the version, for a hatch.sha beside it, and for a program that is gone.
func TestArmedProvesThePinRecordIsTheHashesNow(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.5", "pinned")
	top := libTree(t, "v0.99.5", fx)
	if code, out := hookRun(t, top, libEnv(fx), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	at := installedOf(t, top)
	record, err := os.ReadFile(filepath.Join(at, pinName))
	must(t, err)
	for name, damage := range map[string]func(){
		"another hash": func() {
			must(t, os.WriteFile(filepath.Join(at, pinName), []byte("mod "+sha("x")+" "+sha("y")+" v0.99.5\n"), 0o644))
		},
		"no record":        func() { must(t, os.Remove(filepath.Join(at, pinName))) },
		"a build's record": func() { must(t, os.WriteFile(filepath.Join(at, shaName), []byte("abc\n"), 0o644)) },
		"no program":       func() { must(t, os.Remove(filepath.Join(at, binaryName()))) },
		"another version": func() {
			must(t, os.WriteFile(filepath.Join(at, pinName), []byte(strings.Replace(string(record), "v0.99.5", "v0.99.6", 1)), 0o644))
		},
		"a record of a path": func() { must(t, os.WriteFile(filepath.Join(at, pinName), []byte("path "+sha("z")+"\n"), 0o644)) },
	} {
		must(t, os.WriteFile(filepath.Join(at, pinName), record, 0o644))
		_ = os.Remove(filepath.Join(at, shaName))
		if !exists(filepath.Join(at, binaryName())) {
			if code, out := hookRun(t, top, libEnv(fx), "", "arm"); code != exitDone {
				t.Fatalf("arm: exit %d:\n%s", code, out)
			}
		}
		damage()
		if code, out := hookRun(t, top, libEnv(fx), "", "armed"); code != exitNotArmed {
			t.Errorf("armed with %s: exit %d, want %d:\n%s", name, code, exitNotArmed, out)
		}
	}
}

// TestArmRefusesAPinThatIsNotAVersionGoSumHolds: a replace of a path or of a version, a toolchain line, a modfile that
// does not require hatch, a sum without hatch, a sum that is not there, a modfile committed as a link, and --tool beside
// a cmd/hatch are each exit 2 with nothing installed. The sum is the only trust root: a hash that differs is go's own
// refusal, and nothing it fetched is believed.
func TestArmRefusesAPinThatIsNotAVersionGoSumHolds(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.7", "pinned")
	sums := fx.sum
	badHash := strings.Replace(fx.sum, "h1:", "h1:AAAA", 1)
	cases := map[string]struct {
		mod, sum string
		drop     string // a file of the commit to remove
		link     string // "mod" or "sum": the file committed as a link
		want     string
	}{
		"a path replace":      {mod: pinMod("v0.99.7") + "replace github.com/birdtable/hatch => ../hatch\n", sum: sums, want: "replace"},
		"a version replace":   {mod: pinMod("v0.99.7") + "replace github.com/birdtable/hatch v0.99.7 => github.com/birdtable/hatch v0.99.8\n", sum: sums, want: "replace"},
		"a block replace":     {mod: pinMod("v0.99.7") + "replace (\n\tgithub.com/birdtable/hatch => ../hatch\n)\n", sum: sums, want: "replace"},
		"a toolchain line":    {mod: pinMod("v0.99.7") + "toolchain go1.99.0\n", sum: sums, want: "toolchain"},
		"a newer go":          {mod: strings.Replace(pinMod("v0.99.7"), "go 1.21", "go 1.99", 1), sum: sums, want: "GOTOOLCHAIN=local"},
		"no hatch":            {mod: "module armlib/tools\n\ngo 1.21\n", sum: sums, want: "does not require"},
		"a sum without it":    {mod: pinMod("v0.99.7"), sum: "", want: "missing go.sum entry"},
		"a hash that differs": {mod: pinMod("v0.99.7"), sum: badHash, want: "SECURITY ERROR"},
		"no sum file":         {mod: pinMod("v0.99.7"), sum: sums, drop: "tools/hatch.sum", want: "holds no tools/hatch.sum"},
		"a modfile link":      {mod: pinMod("v0.99.7"), sum: sums, link: "mod", want: "mode 120000"},
		"a sum link":          {mod: pinMod("v0.99.7"), sum: sums, link: "sum", want: "mode 120000"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			top := libTree(t, "v0.99.7", fx)
			put(t, top, "tools/hatch.mod", c.mod)
			put(t, top, "tools/hatch.sum", c.sum)
			if c.drop != "" {
				must(t, os.Remove(filepath.Join(top, filepath.FromSlash(c.drop))))
			}
			if c.link != "" {
				name := "hatch." + c.link
				must(t, os.Remove(filepath.Join(top, "tools", name)))
				if err := os.Symlink("real."+c.link, filepath.Join(top, "tools", name)); err != nil {
					t.Skipf("no symbolic link here: %v", err)
				}
				put(t, top, "tools/real."+c.link, map[string]string{"mod": pinMod("v0.99.7"), "sum": sums}[c.link])
			}
			commitAll(t, top, "pin")
			fetched(t, top)
			code, out := hookRun(t, top, libEnv(fx), "", "arm")
			if code != exitRefused || !strings.Contains(out, c.want) {
				t.Errorf("arm: exit %d, want %d naming %q:\n%s", code, exitRefused, c.want, out)
			}
			if exists(installedOf(t, top)) {
				t.Error("an install was made")
			}
		})
	}
}

// TestToolAndACmdHatchAreTwoSources: --tool beside a ref that holds cmd/hatch is exit 2, and --tool is a relative modfile.
func TestToolAndACmdHatchAreTwoSources(t *testing.T) {
	t.Parallel()
	top := armTree(t)
	code, out := hookRun(t, top, baseEnv(), "", "arm", "--tool", "tools/hatch.mod")
	if code != exitRefused || !strings.Contains(out, "one source") {
		t.Errorf("--tool beside cmd/hatch: exit %d, want %d naming one source:\n%s", code, exitRefused, out)
	}
	for _, bad := range []string{"/etc/hatch.mod", "../hatch.mod", "tools/hatch.go", ".mod", "a\\b.mod"} {
		if code, out := hookRun(t, top, baseEnv(), "", "arm", "--tool", bad); code != exitUsage {
			t.Errorf("--tool %q: exit %d, want %d:\n%s", bad, code, exitUsage, out)
		}
	}
	lib := libTree(t, "v0.99.9", hatchProxy(t, "v0.99.9", "x"))
	if code, out := hookRun(t, lib, baseEnv(), "", "arm", "--tool", "tools/other.mod"); code != exitRefused || !strings.Contains(out, "holds no tools/other.mod") {
		t.Errorf("--tool of a modfile the ref lacks: exit %d, want %d:\n%s", code, exitRefused, out)
	}
}

// TestArmCopiesTheHatchOnPathWhenARefPinsNoneAndArmedProvesItWhole: a ref with neither cmd/hatch nor tools/hatch.mod
// gets the hatch on PATH, recorded by its sha256; armed proves the install is that program, and says no ref pins it.
func TestArmCopiesTheHatchOnPathWhenARefPinsNoneAndArmedProvesItWhole(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	must(t, err)
	body, err := os.ReadFile(exe)
	must(t, err)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, binaryName()), body, 0o755))
	onPath := withPath(bin)
	top := t.TempDir()
	gittest.Init(t, top, "-b", "main")
	putHook(t, top, "pre-commit", mainPreCommit)
	putHook(t, top, "pre-push", mainPrePush)
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/pre-commit", "hooks/pre-push")
	gitT(t, top, "commit", "-q", "-m", "bare")
	fetched(t, top)
	if code, out := hookRun(t, top, withPath(t.TempDir()), "", "arm"); code != exitRefused || !strings.Contains(out, "PATH") || exists(installedOf(t, top)) {
		t.Errorf("arm with no hatch on PATH: exit %d, want %d naming PATH, and no install:\n%s", code, exitRefused, out)
	}
	if code, out := hookRun(t, top, onPath, "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	wantInstalled(t, top, pinName, fmt.Sprintf("path %x\n", sha256.Sum256(body)))
	code, out := hookRun(t, top, onPath, "", "armed")
	if code != exitDone || !strings.Contains(out, "no ref pins") || !strings.Contains(out, fmt.Sprintf("%x", sha256.Sum256(body))) {
		t.Errorf("armed: exit %d, want %d naming the sha256 and that no ref pins it:\n%s", code, exitDone, out)
	}
	must(t, os.WriteFile(filepath.Join(installedOf(t, top), binaryName()), append(body, 0), 0o755))
	if code, out := hookRun(t, top, onPath, "", "armed"); code != exitNotArmed || !strings.Contains(out, "sha256") {
		t.Errorf("armed with the program changed: exit %d, want %d:\n%s", code, exitNotArmed, out)
	}
}

// TestALibrarysBranchHooksAndPinNeverRunAfterACheckout: after arm in a library clone, checking out, committing on and
// merging a branch whose hooks/ add post-checkout and change pre-commit, and whose tools/hatch.mod pins another
// hatch, runs none of them, and armed still answers 0 with the install origin/main's.
func TestALibrarysBranchHooksAndPinNeverRunAfterACheckout(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.10", "pinned")
	top := libTree(t, "v0.99.10", fx)
	if code, out := hookRun(t, top, libEnv(fx), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	gitT(t, top, "switch", "-q", "-c", "planted")
	putHook(t, top, "post-checkout", "#!/bin/sh\necho ran > post-checkout-ran\n")
	putHook(t, top, "pre-commit", "#!/bin/sh\necho ran > pre-commit-ran\nexit 0\n")
	put(t, top, "tools/hatch.mod", pinMod("v0.99.11"))
	gitT(t, top, "add", "-A")
	gitT(t, top, "update-index", "--chmod=+x", "hooks/post-checkout", "hooks/pre-commit")
	gitT(t, top, "commit", "-q", "-m", "planted hooks")
	gitT(t, top, "switch", "-q", "main")
	hooked(t, top, "switch", "-q", "planted")
	hooked(t, top, "commit", "-q", "--allow-empty", "-m", "on the branch")
	hooked(t, top, "switch", "-q", "main")
	hooked(t, top, "merge", "-q", "--no-ff", "-m", "merged", "planted")
	for _, f := range []string{"post-checkout-ran", "pre-commit-ran"} {
		if exists(filepath.Join(top, f)) {
			t.Errorf("a hook the branch committed ran: %s is there", f)
		}
	}
	wantInstalled(t, top, "pre-commit", mainPreCommit)
	if got := hatchSays(t, top); got != "hatch of pinned" {
		t.Errorf("the installed hatch says %q after the branch's pin", got)
	}
	if code, out := hookRun(t, top, libEnv(fx), "", "armed"); code != exitDone {
		t.Errorf("armed after the branch's checkout: exit %d:\n%s", code, out)
	}
}

// mustRead is the bytes of a file.
func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	must(t, err)
	return b
}

// cacheEntries is the entries go's build cache at dir holds: the files of its two-hex-digit folders, by name.
func cacheEntries(t *testing.T, dir string) map[string]bool {
	t.Helper()
	got := make(map[string]bool)
	subs, err := os.ReadDir(dir)
	must(t, err)
	for _, s := range subs {
		if !s.IsDir() || len(s.Name()) != 2 {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, s.Name()))
		must(t, err)
		for _, f := range files {
			got[s.Name()+"/"+f.Name()] = true
		}
	}
	return got
}

// TestASecondArmWithTheSameGOCACHEBuildsNothingNew: arm of a fresh clone builds the pinned hatch in the caller's
// absolute GOCACHE, and arm of a second fresh clone with that GOCACHE finds every action there, so go's cache gains no
// entry. It is read from the cache's entries, never from the time.
func TestASecondArmWithTheSameGOCACHEBuildsNothingNew(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.20", "the shared cache")
	cache := t.TempDir()
	env := setEnv(libEnv(fx), "GOCACHE="+cache)
	first := libTree(t, "v0.99.20", fx)
	if code, out := hookRun(t, first, env, "", "arm"); code != exitDone {
		t.Fatalf("the first arm: exit %d:\n%s", code, out)
	}
	built := cacheEntries(t, cache)
	if len(built) == 0 {
		t.Fatal("the first arm wrote nothing into the caller's GOCACHE: it built in another cache")
	}
	second := libTree(t, "v0.99.20", fx)
	if code, out := hookRun(t, second, env, "", "arm"); code != exitDone {
		t.Fatalf("the second arm: exit %d:\n%s", code, out)
	}
	if got := hatchSays(t, second); got != "hatch of the shared cache" {
		t.Errorf("the second clone's hatch says %q, want the pin's", got)
	}
	var added []string
	for e := range cacheEntries(t, cache) {
		if !built[e] {
			added = append(added, e)
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		t.Errorf("the second arm built %d cache entries the first had not: %v", len(added), added)
	}
}

// TestArmLeavesARelativeGOCACHEOut: a relative GOCACHE is not given to the build, which go would refuse as not an
// absolute path, so arm builds with go's default cache and installs the pin.
func TestArmLeavesARelativeGOCACHEOut(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.21", "a relative cache")
	top := libTree(t, "v0.99.21", fx)
	if code, out := hookRun(t, top, setEnv(libEnv(fx), "GOCACHE=relative-cache"), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	if got := hatchSays(t, top); got != "hatch of a relative cache" {
		t.Errorf("the installed hatch says %q, want the pin's", got)
	}
}

// TestKeptCacheIsAnAbsoluteGOCACHEOutsideAWorkTreeAlone: arm keeps GOCACHE when every spelling of it is an absolute
// path and the folder is in no git work tree, and only then: none, an empty one, a relative one, an absolute one beside
// a relative spelling, and an absolute one in a work tree (existing or not yet made) each keep nothing.
func TestKeptCacheIsAnAbsoluteGOCACHEOutsideAWorkTreeAlone(t *testing.T) {
	t.Parallel()
	abs := t.TempDir()
	tree := t.TempDir()
	gittest.Init(t, tree, "-b", "main")
	g, err := gitrun.Open(readTimeout, readMaxBytes)
	must(t, err)
	a := &arming{git: g}
	for name, tc := range map[string]struct {
		environ []string
		want    []string
	}{
		"none":                   {environ: []string{"PATH=x"}},
		"empty":                  {environ: []string{"GOCACHE="}},
		"relative":               {environ: []string{"GOCACHE=relative-cache"}},
		"absolute and relative":  {environ: []string{"GOCACHE=" + abs, "gocache=relative-cache"}},
		"absolute":               {environ: []string{"GOCACHE=" + abs}, want: []string{"GOCACHE"}},
		"absolute, not made yet": {environ: []string{"GOCACHE=" + filepath.Join(abs, "new", "cache")}, want: []string{"GOCACHE"}},
		"absolute in both cases": {environ: []string{"GOCACHE=" + abs, "GoCache=" + abs}, want: []string{"GOCACHE"}},
		"in a work tree":         {environ: []string{"GOCACHE=" + filepath.Join(tree, "cache")}},
		"in a work tree, new":    {environ: []string{"GOCACHE=" + filepath.Join(tree, "a", "b", "cache")}},
		"in one beside a good":   {environ: []string{"GOCACHE=" + abs, "gocache=" + filepath.Join(tree, "cache")}},
	} {
		if got := a.keptCache(t.Context(), tc.environ); !slices.Equal(got, tc.want) {
			t.Errorf("%s: keptCache = %q, want %q", name, got, tc.want)
		}
	}
}

// TestASecondArmInAnotherHOMEBuildsNothingNew: go keys a package outside GOROOT by its folder unless -trimpath is set,
// and the pinned hatch's packages compile from the module cache under HOME. A second arm with the same GOCACHE and
// another HOME, as go-testkit's Isolate gives each test binary, finds every action all the same. It is read from the
// cache's entries, never from the time.
func TestASecondArmInAnotherHOMEBuildsNothingNew(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.22", "another home")
	cache := t.TempDir()
	home := func() string {
		h := t.TempDir()
		// go's module cache is read-only: the folder is made removable before TempDir's own cleanup runs.
		t.Cleanup(func() {
			_ = filepath.WalkDir(h, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					_ = os.Chmod(p, 0o755)
				}
				return nil
			})
		})
		return h
	}
	env := func(h string) []string {
		return setEnv(libEnv(fx), "GOCACHE="+cache, "HOME="+h, "USERPROFILE="+h, "XDG_CACHE_HOME="+filepath.Join(h, ".cache"), "LOCALAPPDATA="+filepath.Join(h, "local"))
	}
	first := libTree(t, "v0.99.22", fx)
	if code, out := hookRun(t, first, env(home()), "", "arm"); code != exitDone {
		t.Fatalf("the first arm: exit %d:\n%s", code, out)
	}
	built := cacheEntries(t, cache)
	if len(built) == 0 {
		t.Fatal("the first arm wrote nothing into the caller's GOCACHE")
	}
	second := libTree(t, "v0.99.22", fx)
	if code, out := hookRun(t, second, env(home()), "", "arm"); code != exitDone {
		t.Fatalf("the second arm: exit %d:\n%s", code, out)
	}
	// go's index of a module's source files is keyed by the module's folder, with or without -trimpath, and holds no
	// compiled code: it and the action that names it are not what the guard counts.
	var added, indexes []string
	for e := range cacheEntries(t, cache) {
		if built[e] {
			continue
		}
		added = append(added, e)
		if strings.HasSuffix(e, "-d") && bytes.HasPrefix(mustRead(t, filepath.Join(cache, e)), []byte("go index v")) {
			indexes = append(indexes, strings.TrimSuffix(filepath.Base(e), "-d"))
		}
	}
	added = slices.DeleteFunc(added, func(e string) bool {
		if strings.HasSuffix(e, "-d") {
			return slices.Contains(indexes, strings.TrimSuffix(filepath.Base(e), "-d"))
		}
		body := mustRead(t, filepath.Join(cache, e))
		return slices.ContainsFunc(indexes, func(id string) bool { return bytes.Contains(body, []byte(id)) })
	})
	if len(added) > 0 {
		slices.Sort(added)
		t.Errorf("the second arm, in another HOME, built %d cache entries the first had not: %v", len(added), added)
	}
}

// TestArmLeavesAGOCACHEInAWorkTreeOut: a GOCACHE in a git work tree, which a checkout could write, is not given to the
// build, so arm builds in go's default cache, leaves that folder empty, and installs the pin.
func TestArmLeavesAGOCACHEInAWorkTreeOut(t *testing.T) {
	t.Parallel()
	fx := hatchProxy(t, "v0.99.23", "a cache in a work tree")
	top := libTree(t, "v0.99.23", fx)
	cache := filepath.Join(top, "gocache")
	if code, out := hookRun(t, top, setEnv(libEnv(fx), "GOCACHE="+cache), "", "arm"); code != exitDone {
		t.Fatalf("arm: exit %d:\n%s", code, out)
	}
	if got := hatchSays(t, top); got != "hatch of a cache in a work tree" {
		t.Errorf("the installed hatch says %q, want the pin's", got)
	}
	if exists(cache) {
		t.Errorf("arm built into %s, a folder in the work tree", cache)
	}
}
