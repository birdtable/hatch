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
	text := filepath.Join(t.TempDir(), "gitleaks")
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
			filepath.Join(t.TempDir(), "gitleaks"): "found nothing there",
			"gitleaks":                             "found nothing there",
			text:                                   "no Go program",
			self:                                   "found the command",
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
	pin, err := readScannerPin(path)
	if err != nil || pin != (scannerPin{m, m, "v8.1.0"}) {
		t.Fatalf("pin %+v, %v", pin, err)
	}
	build := func(command, module, version string, replace *debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{Path: command, Main: debug.Module{Path: module, Version: version, Replace: replace}}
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
	if err := os.WriteFile(path, []byte(mod+"\nreplace "+m+" => ../g\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readScannerPin(path); err == nil {
		t.Error("a pin that replaces its module is taken")
	}
}
