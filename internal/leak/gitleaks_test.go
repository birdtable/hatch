package leak

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/go-proc/proc"

	"github.com/birdtable/hatch/internal/built"
)

// pinned builds hatch's own pinned gitleaks and returns the program's path.
func pinned(t *testing.T) string {
	t.Helper()
	r := &runner{ctx: context.Background(), first: true, environ: os.Environ(), timeout: 10 * time.Minute}
	bin, err := r.gitleaks()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

// scanWith runs hatch leak with --gitleaks at path, and no module cache or proxy to build one from.
func scanWith(t *testing.T, dir, refs, path string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	environ := append(os.Environ(), "NAMES_FILE="+namesFile(t), "GOPROXY=off", "GOMODCACHE="+t.TempDir(), RefsVar+"="+refs)
	code := Run(context.Background(), dir, environ, []string{"--names-list-env", "NAMES_FILE", "--gitleaks", path}, &out, &errb)
	return code, out.String(), errb.String()
}

// The pinned gitleaks named by --gitleaks scans a push with no module cache and GOPROXY=off, on a first push and
// after one. A path that holds nothing, another program or a file the pushed commit tracks is exit 2.
//
// What it costs when this fails: CI without a module cache has no secrets step, or a push picks its own scanner.
func TestANamedGitleaksIsHeldToThePin(t *testing.T) {
	t.Parallel()
	bin := pinned(t)
	// The module that holds the command is the main module of a program built from a tools module.
	bi, err := built.Read(bin)
	if err != nil || bi.Main.Path != "github.com/zricethezav/gitleaks/v8" || bi.Path != bi.Main.Path || bi.Main.Version == "" {
		t.Fatalf("the pinned build says %v %+v", err, bi)
	}
	first, firstRefs := unpushed(t, map[string]*string{"a.txt": new("hello\n")})
	firstRefs += ":" + topic
	dir, refs := push(t, map[string]string{
		"tools/gitleaks.mod": string(ownMod), "tools/gitleaks.sum": string(ownSum), "tools/bin/other": "#!/bin/sh\n",
	}, "pin")
	head, _, _ := strings.Cut(refs, ":")
	git(t, dir, "update-ref", "refs/remotes/origin/main", head)
	refs += ":" + topic
	text := filepath.Join(t.TempDir(), proc.LocalFileName("gitleaks"))
	if err := os.WriteFile(text, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ dir, refs string }{"a first push": {first, firstRefs}, "a later push": {dir, refs}} {
		if code, out, errb := scanWith(t, c.dir, c.refs, bin); code != exitOK || !strings.Contains(out, "secrets ok") {
			t.Errorf("%s: exit %d\nout %s\nerr %s", name, code, out, errb)
		}
		for path, want := range map[string]string{
			filepath.Join(t.TempDir(), proc.LocalFileName("gitleaks")): "found nothing there",
			proc.LocalFileName("gitleaks"):                             "found nothing there",
			text:                                                       "no Go program",
			self:                                                       "found the command",
		} {
			code, _, errb := scanWith(t, c.dir, c.refs, path)
			if code != exitError || !strings.Contains(errb, want) || !strings.Contains(errb, "wanted github.com/zricethezav/gitleaks/v8") {
				t.Errorf("%s, %s: exit %d, want %q\nerr %s", name, path, code, want, errb)
			}
		}
	}
	for _, path := range []string{"tools/bin/other", "TOOLS/BIN/OTHER", filepath.Join(dir, "tools", "bin", "other")} {
		if code, _, errb := scanWith(t, dir, refs, path); code != exitError || (!strings.Contains(errb, "tracks") && !strings.Contains(errb, "nothing there")) {
			t.Errorf("%s: exit %d\nerr %s", path, code, errb)
		}
	}
	// Another name of a tracked file, which no comparing of names would match.
	alias := filepath.Join(dir, "alias")
	if err := os.Link(filepath.Join(dir, "tools", "bin", "other"), alias); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := scanWith(t, dir, refs, alias); code != exitError || !strings.Contains(errb, "tracks") {
		t.Errorf("a second name of a tracked file: exit %d\nerr %s", code, errb)
	}
	link := filepath.Join(t.TempDir(), "gitleaks")
	if err := os.Symlink(filepath.Join(dir, "tools", "bin", "other"), link); err != nil {
		return // no links here (Windows without the privilege)
	}
	if code, _, errb := scanWith(t, dir, refs, link); code != exitError || !strings.Contains(errb, "tracks") {
		t.Errorf("a link to a tracked file: exit %d\nerr %s", code, errb)
	}
}

// What passes is the pin's command, of its module at exactly its version, unreplaced.
//
// What it costs when this fails: a push is scanned by a gitleaks nobody pinned.
func TestOnlyThePinsOwnBuildPasses(t *testing.T) {
	t.Parallel()
	const m = "example.com/gitleaks/v8"
	path := filepath.Join(t.TempDir(), "go.mod")
	mod := "module tools\n\ngo 1.21\n\ntool " + m + "\n\nrequire " + m + " v8.1.0\n"
	if err := os.WriteFile(path, []byte(mod), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := m + " v8.1.0/go.mod h1:other=\n" + m + " v8.1.0 h1:pinned=\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "go.sum"), []byte(sum), 0o600); err != nil {
		t.Fatal(err)
	}
	pin, err := readScannerPin(path)
	if err != nil || pin != (scannerPin{m, m, "v8.1.0", "h1:pinned="}) {
		t.Fatalf("pin %+v, %v", pin, err)
	}
	build := func(command, module, version string, replace *debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{Path: command, Main: debug.Module{Path: module, Version: version, Sum: "h1:pinned=", Replace: replace}}
	}
	for want, bi := range map[string]*debug.BuildInfo{
		"":                  build(m, m, "v8.1.0", nil),
		"the command":       build(m+"/x", m, "v8.1.0", nil),
		"the module":        build(m, "tools", "v8.1.0", nil),
		"a replaced module": build(m, m, "v8.1.0", &debug.Module{Path: "../g"}),
		"no version":        build(m, m, "", nil),
		`version "(devel)"`: build(m, m, "(devel)", nil),
		`version "v8.2.0"`:  build(m, m, "v8.2.0", nil),
	} {
		if got := pin.differs(bi); (got == "") != (want == "") || !strings.HasPrefix(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	other := build(m, m, "v8.1.0", nil)
	other.Main.Sum = "h1:changed="
	local := build(m, m, "v8.1.0", nil)
	local.Main.Sum = ""
	dep := build(m, m, "v8.1.0", nil)
	dep.Deps = []*debug.Module{{Path: "example.com/d", Replace: &debug.Module{Path: "../d"}}}
	for want, bi := range map[string]*debug.BuildInfo{"the sum": other, "no sum": local, "a replaced dependency": dep} {
		if got := pin.differs(bi); !strings.HasPrefix(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	unsummed := pin
	unsummed.sum = ""
	if got := unsummed.differs(build(m, m, "v8.1.0", nil)); !strings.HasPrefix(got, "no line") {
		t.Errorf("a pin with no sum: %q", got)
	}
	if err := os.WriteFile(path, []byte(mod+"\nreplace "+m+" => ../g\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readScannerPin(path); err == nil {
		t.Error("a pin that replaces its module is taken")
	}
}

// A tracked name that the file system takes for the program's name is the program: the Kelvin sign is k on a Mac,
// and three bytes where k is one. Where the two are told apart, the name asked for holds nothing.
//
// What it costs when this fails: a branch brings its own scanner under a name the refusal does not match.
func TestATrackedFileUnderAnotherSpellingIsRefused(t *testing.T) {
	t.Parallel()
	dir, refs := push(t, map[string]string{
		"tools/gitleaks.mod": string(ownMod), "tools/gitleaks.sum": string(ownSum), "tools/bin/gitlea\u212as": "#!/bin/sh\n",
	}, "pin")
	head, _, _ := strings.Cut(refs, ":")
	git(t, dir, "update-ref", "refs/remotes/origin/main", head)
	if _, err := os.Stat(filepath.Join(dir, "tools", "bin", "gitleaks")); err != nil {
		return // this file system tells the two apart
	}
	if code, _, errb := scanWith(t, dir, refs+":"+topic, "tools/bin/gitleaks"); code != exitError || !strings.Contains(errb, "tracks") {
		t.Errorf("exit %d\nerr %s", code, errb)
	}
}

// A link outside the tree to a tracked link in it that leads outside again: the pushed commit's link picks the
// program.
//
// What it costs when this fails: a branch points the caller's link at a scanner of its choosing.
func TestATrackedLinkOnTheWayIsRefused(t *testing.T) {
	t.Parallel()
	dir, refs := push(t, map[string]string{"tools/gitleaks.mod": string(ownMod), "tools/gitleaks.sum": string(ownSum)}, "pin")
	base, _, _ := strings.Cut(refs, ":")
	git(t, dir, "update-ref", "refs/remotes/origin/main", base)
	outside := filepath.Join(t.TempDir(), "gitleaks")
	if err := os.WriteFile(outside, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	hop := filepath.Join(dir, "tools", "hop")
	// The committed link's target is relative: an absolute one holds the temporary folder's path, under a user's home on
	// Windows, and the public-text step refuses that commit before the link is looked at.
	to, err := filepath.Rel(filepath.Dir(hop), outside)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, hop); err != nil {
		return // no links here (Windows without the privilege)
	}
	git(t, dir, "add", "tools/hop")
	git(t, dir, "commit", "-q", "-m", "hop")
	named := filepath.Join(t.TempDir(), "gitleaks")
	if err := os.Symlink(hop, named); err != nil {
		t.Fatal(err)
	}
	refs = git(t, dir, "rev-parse", "HEAD") + ":" + base + ":" + topic
	if code, _, errb := scanWith(t, dir, refs, named); code != exitError || !strings.Contains(errb, "tracks") {
		t.Errorf("exit %d\nerr %s", code, errb)
	}
}

// Windows starts name.exe for name, so there the name checked ends in .exe.
//
// What it costs when this fails: the file read is not the file run.
func TestOnWindowsTheNameEndsInExe(t *testing.T) {
	t.Parallel()
	for bin, want := range map[string]bool{"a/gitleaks": false, "a/gitleaks.exe": true, "a/gitleaks.EXE": true, "a/gitleaks.bat": false} {
		if got := startable(".exe", bin); got != want {
			t.Errorf("%s: %v", bin, got)
		}
	}
	if !startable("", "a/gitleaks") {
		t.Error("elsewhere the name is the file")
	}
}

// A link whose target has a root and no drive, as Windows takes one, leads from the drive's root: the tracked file
// it names is met. Elsewhere the same target is an absolute path.
//
// What it costs when this fails: the walk reads another file than the system opens.
func TestALinkToARootedTargetIsFollowedFromTheRoot(t *testing.T) {
	t.Parallel()
	dir, refs := push(t, map[string]string{
		"tools/gitleaks.mod": string(ownMod), "tools/gitleaks.sum": string(ownSum), "tools/other": "#!/bin/sh\n",
	}, "pin")
	head, _, _ := strings.Cut(refs, ":")
	git(t, dir, "update-ref", "refs/remotes/origin/main", head)
	to := filepath.Join(dir, "tools", "other")
	link := filepath.Join(t.TempDir(), proc.LocalFileName("gitleaks"))
	if err := os.Symlink(to[len(filepath.VolumeName(to)):], link); err != nil {
		return // no links here (Windows without the privilege)
	}
	if code, _, errb := scanWith(t, dir, refs+":"+topic, link); code != exitError || !strings.Contains(errb, "tracks") {
		t.Errorf("exit %d\nerr %s", code, errb)
	}
}

// The pinned gitleaks under a name without .exe is refused where Windows would start another file for that name,
// and runs elsewhere.
//
// What it costs when this fails: the file read is not the file run.
func TestThePinnedProgramWithoutExeIsRefusedOnWindows(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(pinned(t))
	if err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(t.TempDir(), "gitleaks")
	if err := os.WriteFile(bare, b, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, refs := unpushed(t, map[string]*string{"a.txt": new("hello\n")})
	code, out, errb := scanWith(t, dir, refs+":"+topic, bare)
	if proc.LocalFileName("gitleaks") == "gitleaks" {
		if code != exitOK {
			t.Errorf("exit %d\nout %s\nerr %s", code, out, errb)
		}
	} else if code != exitError || !strings.Contains(errb, "without .exe") {
		t.Errorf("exit %d\nerr %s", code, errb)
	}
}
