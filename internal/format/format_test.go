package format

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func plant(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

const clean = "package x\n"

// A folder of formatted files is green, and one misformatted file is red, named on stdout.
//
// What it costs when this fails: unformatted code reaches a push, or a push is refused on clean code.
func TestAMisformattedFileIsRedAndNamed(t *testing.T) {
	t.Parallel()
	good := plant(t, map[string]string{"a.go": clean})
	if code, out, errb := run(t, "--dir", good); code != 0 || out != "" {
		t.Errorf("formatted: exit %d, out %q, err %q, want 0", code, out, errb)
	}
	bad := plant(t, map[string]string{"a.go": clean, "b.go": "package x\nfunc  f( ) {}\n"})
	code, out, errb := run(t, "--dir", bad)
	if code != 1 || out != "b.go\n" || !strings.Contains(errb, "1 files would change") {
		t.Errorf("misformatted: exit %d, out %q, err %q, want 1 naming b.go", code, out, errb)
	}
}

// A file gofmt cannot parse is red, with gofmt's words.
//
// What it costs when this fails: a file that does not compile passes the format check.
func TestAFileGofmtCannotParseIsRed(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{"a.go": "package x\nfunc {\n"})
	code, _, errb := run(t, "--dir", dir)
	if code != 1 || !strings.Contains(errb, "gofmt exited 2") {
		t.Errorf("unparsable: exit %d, err %q, want 1 and gofmt's exit", code, errb)
	}
}

// A flag it does not know, an extra word and an empty --dir are exit 2 with the usage.
//
// What it costs when this fails: a mistyped row checks nothing and is green.
func TestAWrongFlagIsAUsageError(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--no"}, {"extra"}, {"--dir", ""}} {
		if code, _, errb := run(t, args...); code != 2 || !strings.Contains(errb, "usage: hatch fmt") {
			t.Errorf("hatch fmt %q: exit %d, err %q, want 2 and the usage", args, code, errb)
		}
	}
}

// With no gofmt on PATH the command is exit 3, not green.
//
// What it costs when this fails: a host without gofmt passes every file.
func TestNoGofmtOnPathIsExit3(t *testing.T) {
	t.Setenv("PATH", "")
	if code, _, errb := run(t, "--dir", t.TempDir()); code != 3 || !strings.Contains(errb, "gofmt not found") {
		t.Errorf("no gofmt: exit %d, err %q, want 3", code, errb)
	}
}
