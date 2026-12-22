package leak

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/shim"
)

const releasePin = "module example.com/lib/tools/hatch\n\ngo 1.27\n\ntool github.com/birdtable/hatch/cmd/hatch\n\n" +
	"require github.com/birdtable/hatch v0.14.0\n"

// onShim is a branch off a base ref holding an old hook, whose one commit holds files and nothing else under hooks/,
// each hooks file executable unless its name is in plain. It returns the folder and the base.
func onShim(t *testing.T, files map[string]string, plain ...string) (string, string) {
	t.Helper()
	dir, b := hooksRepo(t, map[string]string{"hooks/pre-push": v1}, map[string]string{"README": "main\n"})
	git(t, dir, "config", "core.autocrlf", "false")
	git(t, dir, "merge", "-q", "--no-edit", "main")
	git(t, dir, "rm", "-q", "hooks/pre-push")
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", name)
		if strings.HasPrefix(name, "hooks/") {
			mode := "+x"
			for _, n := range plain {
				if n == name {
					mode = "-x"
				}
			}
			git(t, dir, "update-index", "--chmod="+mode, name)
		}
	}
	git(t, dir, "commit", "-q", "-m", "onto the shim")
	return dir, b
}

// leakRange leaks HEAD over b.
func leakRange(t *testing.T, dir, b string) (int, string, string) {
	t.Helper()
	return leak(t, dir, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+b)
}

// A change that leaves hooks/ as hatch's shim alone, beside a release pin, passes the hooks step with no variable.
//
// What it costs when this fails: a library cannot take the shim, or change its pin with it, without a lead's switch.
func TestHatchsShimBesideAReleasePinNeedsNoVariable(t *testing.T) {
	t.Parallel()
	dir, b := onShim(t, map[string]string{shim.Path: shim.Text, shim.PinPath: releasePin})
	_, out, errb := leakRange(t, dir, b)
	if !strings.Contains(out, "hooks ok, hooks/ is hatch's shim beside a release pin (v0.14.0), so no variable is needed for hooks/pre-push") || strings.Contains(out, "hooks refused") {
		t.Errorf("passed?\nout %s\nerr %s", out, errb)
	}
}

// Anything else under hooks/, or the shim beside a pin that is no release, is refused without the variable.
//
// What it costs when this fails: a hand-edited hook, or a shim that runs code no release vouches for, is pushed
// with nobody having said so.
func TestAnythingButTheShimBesideAReleasePinIsRefused(t *testing.T) {
	t.Parallel()
	good := func() map[string]string { return map[string]string{shim.Path: shim.Text, shim.PinPath: releasePin} }
	with := func(name, text string) map[string]string { m := good(); m[name] = text; return m }
	cases := map[string]struct {
		files map[string]string
		plain []string
	}{
		"an edited shim":         {files: with(shim.Path, shim.Text+"true\n")},
		"a shim cut short":       {files: with(shim.Path, strings.TrimSuffix(shim.Text, "\n"))},
		"a shim with CRLF":       {files: with(shim.Path, strings.ReplaceAll(shim.Text, "\n", "\r\n"))},
		"a shim not executable":  {files: good(), plain: []string{shim.Path}},
		"another hook beside it": {files: with("hooks/pre-commit", shim.Text)},
		"the shim elsewhere":     {files: map[string]string{"hooks/other": shim.Text, shim.PinPath: releasePin}},
		"no pin":                 {files: map[string]string{shim.Path: shim.Text}},
		"an untagged pin":        {files: with(shim.PinPath, strings.Replace(releasePin, "v0.14.0", "v0.11.1-0.20261130163556-3abcedc467a5", 1))},
		"a replaced pin":         {files: with(shim.PinPath, releasePin+"\nreplace github.com/birdtable/hatch => ../hatch\n")},
		"the hook removed":       {files: map[string]string{shim.PinPath: releasePin}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir, b := onShim(t, c.files, c.plain...)
			var code int
			var out, errb string
			// One goes through the whole check, the rest through the hooks step.
			if name == "an edited shim" {
				code, out, errb = leakRange(t, dir, b)
			} else {
				code, out, errb = stepped(t, dir, []string{"hooks"}, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+b)
			}
			if code != 1 || !strings.Contains(out, "hooks refused") || !strings.Contains(errb, "set "+AllowHooksVar+"=1") {
				t.Errorf("refused? exit %d\nout %s\nerr %s", code, out, errb)
			}
		})
	}
}

// --warm checks nothing and needs no names list: it builds the base ref's scanner, and answers 2 when it cannot.
//
// What it costs when this fails: the first push after a pin move builds the scanner inside the push check's time.
func TestWarmBuildsTheScannerAndNeedsNoNamesList(t *testing.T) {
	t.Parallel()
	dir, _ := push(t, map[string]string{"a.txt": "a\n"}, "add a")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	var out, errb strings.Builder
	code := Run(t.Context(), dir, os.Environ(), []string{"--warm"}, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "has no tools/gitleaks.mod") || out.Len() != 0 {
		t.Errorf("exit %d\nout %s\nerr %s", code, out.String(), errb.String())
	}
}
