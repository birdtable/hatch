package charter

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// plant writes a module of files (path -> content) and a README into a fresh folder.
func plant(t *testing.T, readme string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module example.com/lib\n\ngo 1.22\n"
	files["README.md"] = readme
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func run(t *testing.T, dir string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := check(context.Background(), dir, "README.md", &out, &errb)
	return code, out.String(), errb.String()
}

const pkg = "package x\n"

// A line that names exactly the public packages is green, and a nested package, an internal one, a cmd one and
// a folder with only tests are no part of its own.
//
// What it costs when this fails: a library's check is red on a line that is right, or green on one that is not.
func TestAChartersLineThatNamesTheModulesPackagesIsGreen(t *testing.T) {
	t.Parallel()
	dir := plant(t, "<p>banner</p>\n\n# lib\n\nThe look of a program: ui, uitest\n\nmore\n", map[string]string{
		"ui/ui.go":              pkg,
		"uitest/a.go":           pkg,
		"uitest/golden/g.go":    pkg,
		"internal/x/x.go":       pkg,
		"cmd/lib/main.go":       "package main\nfunc main() {}\n",
		"onlytests/x_test.go":   pkg,
		"uitest/golden/doc.txt": "x",
	})
	if code, out, errb := run(t, dir); code != 0 {
		t.Fatalf("exit %d, want 0\n%s%s", code, out, errb)
	}
}

// A package the line does not name, a name with no package, a name given twice, and a tagline with no parts are
// each red with their line.
//
// What it costs when this fails: a drift between a library's line and its packages passes a push.
func TestAChartersLineThatDriftsFromThePackagesIsRed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, readme, want string
		files              map[string]string
	}{
		{"unnamed package", "# lib\n\nThe look: ui\n", "package measure is not named by the charter line", map[string]string{"ui/a.go": pkg, "measure/a.go": pkg}},
		{"name with no package", "# lib\n\nThe look: ui, shell\n", "names shell, which is no package", map[string]string{"ui/a.go": pkg}},
		{"name twice", "# lib\n\nThe look: ui, ui\n", "names ui twice", map[string]string{"ui/a.go": pkg}},
		{"no parts", "# lib\n\nOne terminal look.\n", "has no parts", map[string]string{"ui/a.go": pkg}},
		{"a character off", "# lib\n\nThe look: uitest\n", "package ui is not named", map[string]string{"ui/a.go": pkg, "uitest/a.go": pkg}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			code, out, errb := run(t, plant(t, c.readme, c.files))
			if code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("exit %d, want 1 with %q\n%s%s", code, c.want, out, errb)
			}
		})
	}
}

// The root package is the last element of the module path.
//
// What it costs when this fails: a library whose package is its root is red on its own name.
func TestTheRootPackageIsTheModulesLastElement(t *testing.T) {
	t.Parallel()
	if code, out, errb := run(t, plant(t, "# lib\n\nIt: lib, sub\n", map[string]string{"a.go": pkg, "sub/a.go": pkg})); code != 0 {
		t.Errorf("exit %d, want 0\n%s%s", code, out, errb)
	}
	if got := Part("example.com/lib/v2", "example.com/lib/v2"); got != "lib" {
		t.Errorf("Part of a v2 root = %q, want lib", got)
	}
}

// A README with no tagline, or no heading, is a usage error, and the tagline skips comments and HTML blocks.
//
// What it costs when this fails: a README that gives no line is read as one, or a banner is taken for the line.
func TestTheTaglineIsTheFirstPlainLineAfterTheHeading(t *testing.T) {
	t.Parallel()
	got, err := Tagline("<p align=\"center\">\n  <img src=x>\n</p>\n\n# h\n\n<!-- c -->\n\n  A line: a, b  \n")
	if err != nil || got != "A line: a, b" {
		t.Errorf("Tagline = %q, %v", got, err)
	}
	for _, bad := range []string{"no heading\n", "# h\n\n## next\n", "# h\n\n"} {
		if _, err := Tagline(bad); err == nil {
			t.Errorf("Tagline(%q): want an error", bad)
		}
	}
	code, _, errb := run(t, plant(t, "no heading\n", map[string]string{"a.go": pkg}))
	if code != 2 || !strings.Contains(errb, "README.md") {
		t.Errorf("exit %d, want 2 naming README.md\n%s", code, errb)
	}
}

// A flag that is none, or a stray argument, prints the usage and exits 2.
//
// What it costs when this fails: a mistyped call is green.
func TestACharterWithAWrongFlagIsAUsageError(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	if code := Run(context.Background(), []string{"stray"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage: hatch charter") {
		t.Errorf("exit %d\n%s", code, errb.String())
	}
}
