package oscalls

import (
	"bytes"
	"fmt"
	"go/version"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/birdtable/hatch/internal/census"
)

// plant writes a module of files into a fresh folder.
func plant(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module plant\n\ngo 1.27.4\n"
	for name, text := range files {
		at := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// decisions are the shipped ones, without the names in gone.
func decisions(t *testing.T, gone ...string) map[string]decision {
	t.Helper()
	ds, err := parse(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range gone {
		if ds[name].kind == "" {
			t.Fatalf("the decisions hold no line for %s, so nothing is planted", name)
		}
		delete(ds, name)
	}
	return ds
}

// rows are the first two fields of each line judge printed, its file and identifier.
func rows(out string) []string {
	var got []string
	for line := range strings.Lines(out) {
		f := strings.Split(line, "\t")
		got = append(got, f[0]+" "+f[1])
	}
	return got
}

// held is what stands against ds under the census of goVersion, and what is only said. Under a Go
// newer than own, the one hatch is built with, a line whose name is gone is said: only a name with no
// decision is red.
func held(c *census.Census, ds map[string]decision, goVersion, own string) (red, said []string) {
	open := undecided(c, ds)
	for _, name := range slices.Sorted(maps.Keys(open)) {
		red = append(red, fmt.Sprintf("%s: %s differs by system (%s) and has no decision in calls.txt", goVersion, name, open[name]))
	}
	var gone []string
	for _, name := range stale(c, ds, goVersion) {
		gone = append(gone, fmt.Sprintf("%s: calls.txt decides %s, which the census does not find to differ", goVersion, name))
	}
	if version.Compare(goVersion, own) > 0 {
		return red, gone
	}
	return append(red, gone...), nil
}

// ownToolchain is the Go hatch's own go.mod says it is built with.
func ownToolchain(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.Toolchain == nil {
		t.Fatal("go.mod names no toolchain")
	}
	return f.Toolchain.Name
}

// Every identifier of this toolchain's census is decided, and every decision names one.
func TestEveryDifferingIdentifierIsDecided(t *testing.T) {
	t.Parallel()
	c, goVersion, err := census.OfDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	red, said := held(c, decisions(t), goVersion, ownToolchain(t))
	for _, line := range red {
		t.Error(line)
	}
	for _, line := range said {
		t.Log(line)
	}
}

func TestUnderANewerGoOnlyAnUndecidedNameIsRed(t *testing.T) {
	t.Parallel()
	c, goVersion, err := census.OfDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	ds := decisions(t, "os.Chown")
	ds["os.NoSuchName"] = decision{name: "os.NoSuchName", kind: allow}
	open := goVersion + ": os.Chown differs by system"
	gone := goVersion + ": calls.txt decides os.NoSuchName,"
	starts := func(lines []string, want ...string) bool {
		return slices.EqualFunc(lines, want, strings.HasPrefix)
	}
	if red, said := held(c, ds, goVersion, goVersion); !starts(red, open, gone) || said != nil {
		t.Errorf("under hatch's own Go: red %q, said %q", red, said)
	}
	if red, said := held(c, ds, goVersion, "go1.1"); !starts(red, open) || !starts(said, gone) {
		t.Errorf("under a newer Go: red %q, said %q", red, said)
	}
}

func TestALineOfALaterGoIsNotStaleBeforeIt(t *testing.T) {
	t.Parallel()
	ds, err := parse("os.NoSuchBan ban v0.36.0 go1.28 use another\nos.NoSuchName allow go1.28 it is the same\n")
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range ds {
		if d.from != "go1.28" || strings.HasPrefix(d.text, "go1") {
			t.Errorf("%s: read from %q with the text %q", name, d.from, d.text)
		}
	}
	c, _, err := census.OfDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := stale(c, ds, "go1.27.5"); got != nil {
		t.Errorf("under an earlier Go: %q is stale", got)
	}
	for _, v := range []string{"go1.28rc1", "go1.28.0", "go1.29.1"} {
		if got := stale(c, ds, v); !slices.Equal(got, []string{"os.NoSuchBan", "os.NoSuchName"}) {
			t.Errorf("under %s: %q is stale", v, got)
		}
	}
}

// The plants: a banned call in a test file, one in a file built for Windows alone, and an undecided
// one, each refused on whichever system runs this.
func TestPlantsAreRefused(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"a.go": "package a\n\nimport \"os\"\n\nfunc F() { _ = os.Chown(\"x\", 0, 0) }\n",
		"a_test.go": "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" +
			"func TestF(t *testing.T) { remove := os.Remove; _ = remove(\"x\") }\n",
		"a_windows.go": "package a\n\nimport x \"os\"\n\nfunc g() {\n\t_ = x.Chdir(\"x\")\n\t_ = x.ProcAttr{Sys: nil}\n}\n",
		"b.go":         "//go:build never\n\npackage a\n",
	})
	var out, errs bytes.Buffer
	n, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t, "os.Chown"), &out, &errs)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a.go os.Chown",
		"a_test.go os.Remove",
		"a_windows.go os.Chdir",
		"a_windows.go os.ProcAttr",
		"a_windows.go os.ProcAttr.Sys",
		"b.go unread",
	}
	if got := rows(out.String()); !slices.Equal(got, want) || n != len(want) {
		t.Errorf("refused %d uses %q, want %q\n%s", n, got, want, errs.String())
	}
	for _, say := range []string{"a_windows.go:6: os.Chdir", "b.go: not read: no load builds it", "undecided at go"} {
		if !strings.Contains(errs.String(), say) {
			t.Errorf("stderr does not say %q:\n%s", say, errs.String())
		}
	}
}

// A method, a field reached through an embedded one, and a blank import of a banned package are uses.
func TestReadByTypes(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"a.go": "package a\n\nimport (\n\t\"os\"\n\t_ \"os/user\"\n)\n\n" +
			"type box struct{ os.ProcAttr }\n\n" +
			"func F(f *os.File, b box) { _ = f.Chdir(); _ = b.Sys }\n",
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	want := []string{"a.go os.File.Chdir", "a.go os.ProcAttr", "a.go os.ProcAttr.Sys", "a.go os/user.*"}
	if got := rows(out.String()); !slices.Equal(got, want) {
		t.Errorf("refused %q, want %q", got, want)
	}
}

// A file only a build with cgo holds is read, and what cgo adds to it is no use.
func TestReadsWithCgoOn(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"a.go": "package a\n",
		"b.go": "//go:build cgo\n\npackage a\n\nimport \"C\"\n\nimport \"os\"\n\nvar _ = os.Chdir\n",
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	if got, want := rows(out.String()), []string{"b.go os.Chdir"}; !slices.Equal(got, want) {
		t.Errorf("refused %q, want %q\n%s", got, want, errs.String())
	}
}

// Without a C compiler a file that needs one is an error on the whole module, and on part of it is
// named and refuses nothing.
func TestNoCompiler(t *testing.T) {
	t.Parallel()
	environ := append(os.Environ(), "CC="+filepath.Join(t.TempDir(), "no-compiler"))
	dir := plant(t, map[string]string{
		"a.go": "package a\n",
		"b.go": "//go:build cgo\n\npackage a\n\nimport \"C\"\n",
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: environ, patterns: []string{"./..."}}, decisions(t), &out, &errs); err == nil {
		t.Errorf("the whole module passed with b.go unread:\n%s", errs.String())
	}
	errs.Reset()
	n, err := judge(t.Context(), module{dir: dir, environ: environ, patterns: []string{"."}}, decisions(t), &out, &errs)
	if err != nil || n != 0 || !strings.Contains(errs.String(), "b.go: not read") {
		t.Errorf("part of the module: %d refused, error %v, stderr %q: want none, and b.go named", n, err, errs.String())
	}
}

// A file is named from the repository's root, not the module's.
func TestPathsAreFromTheRepositorysRoot(t *testing.T) {
	t.Parallel()
	repo := plant(t, map[string]string{
		".git/HEAD":  "",
		"sub/go.mod": "module sub\n\ngo 1.27.4\n",
		"sub/a.go":   "package a\n\nimport \"os\"\n\nvar _ = os.Chdir\n",
		"sub/b.go":   "//go:build never\n\npackage a\n",
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: filepath.Join(repo, "sub"), environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	if got, want := rows(out.String()), []string{"sub/a.go os.Chdir", "sub/b.go unread"}; !slices.Equal(got, want) {
		t.Errorf("refused %q, want %q\n%s", got, want, errs.String())
	}
}

// A module that does not type is an error, not a pass.
func TestUnreadableModuleIsNoPass(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{"a.go": "package a\n\nfunc F() { missing() }\n"})
	var out, errs bytes.Buffer
	_, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("error %v: want the type error", err)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"",
		"os.* allow it is fine\n",
		"os.Chdir ban use something else\n",
		"os.Chdir allow\n",
		"os.Chmod allow why\nos.Chdir allow why\n",
		"os.Chdir allow why\nos.Chdir allow why\n",
	} {
		if _, err := parse(text); err == nil {
			t.Errorf("parse(%q) took it", text)
		}
	}
}

// A run on named folders reads one whose files are all of one system, or all of cgo, and names one
// no load can build.
func TestAPartialRunOfAOneSystemFolder(t *testing.T) {
	t.Parallel()
	const use = "package a\n\nimport \"os\"\n\nvar _ = os.Chdir\n"
	dir := plant(t, map[string]string{
		"win/a_windows.go": use,
		"cg/a.go":          "//go:build cgo\n\npackage a\n\nimport \"C\"\n\nimport \"os\"\n\nvar _ = os.Chdir\n",
		"none/a.go":        "//go:build never\n\n" + use,
	})
	for folder, want := range map[string]struct {
		rows []string
		say  string
	}{
		"win":  {[]string{"win/a_windows.go os.Chdir"}, "os.Chdir"},
		"cg":   {[]string{"cg/a.go os.Chdir"}, "os.Chdir"},
		"none": {nil, "none/a.go: not read"},
	} {
		var out, errs bytes.Buffer
		if _, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./" + folder}}, decisions(t), &out, &errs); err != nil {
			t.Errorf("%s: %v", folder, err)
			continue
		}
		if got := rows(out.String()); !slices.Equal(got, want.rows) || !strings.Contains(errs.String(), want.say) {
			t.Errorf("%s: %q, want %q and %q on stderr\n%s", folder, got, want.rows, want.say, errs.String())
		}
	}
}

func TestALineCommentHidesNothing(t *testing.T) {
	t.Parallel()
	const head = "package a\n\nimport \"os\"\n\n"
	dir := plant(t, map[string]string{
		"a/away.go":  head + "//line /elsewhere/x.go:1\nvar _ = os.Chown\n",
		"a/other.go": head + "//line away.go:1\nvar _ = os.Chown\n",
		"a/top.go":   "//line /elsewhere/y.go:1\n" + head + "var _ = os.Chown\n",
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	want := []string{"a/away.go os.Chown", "a/other.go os.Chown", "a/top.go os.Chown"}
	if got := rows(out.String()); !slices.Equal(got, want) || !strings.Contains(errs.String(), "a/away.go:6: os.Chown") {
		t.Errorf("%q, want %q, at the line the use stands on\n%s", got, want, errs.String())
	}

	// What cgo made is read through such comments, so one that leaves its file is no pass: below the
	// package clause or above it, on the whole module or one folder.
	for where, text := range map[string]string{
		"below": "package cg\n\nimport \"C\"\n\nimport \"os\"\n\n//line /elsewhere/x.go:1\nvar _ = os.Chown\n",
		"above": "//line /elsewhere/y.go:1\npackage cg\n\nimport \"C\"\n\nimport \"os\"\n\nvar _ = os.Chown\n",
	} {
		dir = plant(t, map[string]string{"cg/a.go": text})
		for _, pattern := range []string{"./...", "./cg"} {
			out.Reset()
			_, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{pattern}}, decisions(t), &out, &errs)
			if err == nil || !strings.Contains(err.Error(), "//line") {
				t.Errorf("a cgo file, %s the package clause, %s: %v, %q", where, pattern, err, out.String())
			}
		}
	}
}

func TestAnImportedTestdataPackageIsRead(t *testing.T) {
	t.Parallel()
	const chown = "\n\nimport \"os\"\n\nvar _ = os.Chown\n"
	dir := plant(t, map[string]string{
		"a/a.go":              "package a\n\nimport \"plant/testdata/osx\"\n\nvar _ = osx.F\n",
		"testdata/osx/o.go":   "package osx\n\nimport (\n\t\"os\"\n\t\"plant/_under\"\n)\n\nvar _ = os.Chown\n\nvar F = under.F\n",
		"testdata/osx/n.go":   "//go:build never\n\npackage osx" + chown,
		"_under/u.go":         "package under" + chown + "\nvar F = 1\n",
		"testdata/alone/x.go": "package alone" + chown,
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	want := []string{"_under/u.go os.Chown", "testdata/osx/n.go unread", "testdata/osx/o.go os.Chown"}
	if got := rows(out.String()); !slices.Equal(got, want) || strings.Contains(errs.String(), "alone") {
		t.Errorf("%q, want %q and nothing of testdata/alone\n%s", got, want, errs.String())
	}
}

func TestNoDriverAnswersForTheGoCommand(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{"a.go": "package a\n\nimport \"os\"\n\nvar _ = os.Chown\n"})
	environ := append(os.Environ(), "GOPACKAGESDRIVER="+filepath.Join(dir, "none"))
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: environ, patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.go os.Chown"}; !slices.Equal(rows(out.String()), want) {
		t.Errorf("%q, want %q", rows(out.String()), want)
	}
}

func TestAnImportedFolderIsLookedIn(t *testing.T) {
	t.Parallel()
	const chown = "\n\nimport \"os\"\n\nvar _ = os.Chown\n"
	const never = "//go:build never\n\npackage "
	dir := plant(t, map[string]string{
		"a/a.go": "package a\n\nimport (\n\tgm \"plant/gm\"\n\thid \"plant/.hid\"\n\tlink \"plant/link\"\n)\n\n" +
			"var _ = gm.F + hid.F + link.F\n",
		".hid/p.go":       "package hid\n\nconst F = 1\n",
		".hid/c.go":       "package hid\n\nimport \"C\"" + chown,
		"_real/p.go":      "package link\n\nconst F = 1\n",
		"_real/n.go":      never + "link\n",
		"gm/p.go":         "package gm\n\nconst F = 1\n",
		"gm/n.go":         never + "gm\n",
		"gm/go.mod/x.txt": "a folder, not a file\n",
		// The external test of t has the path plant/t_test, as this linked folder does.
		"t/t.go":      "package t\n",
		"t/t_test.go": "package t_test\n",
		"_tt/p.go":    "package tt" + chown + "\nconst F = 1\n",
		"u/u.go":      "package u\n\nimport tt \"plant/t_test\"\n\nvar _ = tt.F\n",
	})
	for link, to := range map[string]string{"link": "_real", "t_test": "_tt"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	want := []string{".hid/c.go os.Chown", "gm/n.go unread", "link/n.go unread", "t_test/p.go os.Chown"}
	if got := rows(out.String()); !slices.Equal(got, want) {
		t.Errorf("%q, want %q\n%s", got, want, errs.String())
	}
}
