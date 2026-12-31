package oscalls

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/census"
)

// plant writes a module of files into a fresh folder.
func plant(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module plant\n\ngo 1.27.4\n"
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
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

// Every identifier of this toolchain's census is decided, and every decision names one.
func TestEveryDifferingIdentifierIsDecided(t *testing.T) {
	t.Parallel()
	c, version, err := census.OfDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	ds := decisions(t)
	open := undecided(c, ds)
	for _, name := range slices.Sorted(maps.Keys(open)) {
		t.Errorf("%s: %s differs by system (%s) and has no decision in calls.txt", version, name, open[name])
	}
	for _, name := range stale(c, ds) {
		t.Errorf("%s: calls.txt decides %s, which the census does not find to differ", version, name)
	}
}

// The plants: a banned call in a test file, one in a file built for Windows alone, and an undecided
// one, each refused on whichever system runs this.
func TestPlantsAreRefused(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"a.go": "package a\n\nimport \"os\"\n\nfunc F() { f, _ := os.Open(\"x\"); _ = f.Close() }\n",
		"a_test.go": "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" +
			"func TestF(t *testing.T) { remove := os.Remove; _ = remove(\"x\") }\n",
		"a_windows.go": "package a\n\nimport x \"os\"\n\nfunc g() {\n\t_ = x.Chmod(\"x\", 0)\n\t_ = x.ProcAttr{Sys: nil}\n}\n",
		"b.go":         "//go:build never\n\npackage a\n",
	})
	var out, errs bytes.Buffer
	n, err := judge(t.Context(), dir, []string{"./..."}, decisions(t, "os.Open"), &out, &errs)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a.go os.Open",
		"a_test.go os.Remove",
		"a_windows.go os.Chmod",
		"a_windows.go os.ProcAttr",
		"a_windows.go os.ProcAttr.Sys",
	}
	if got := rows(out.String()); !slices.Equal(got, want) || n != len(want) {
		t.Errorf("refused %d uses %q, want %q\n%s", n, got, want, errs.String())
	}
	for _, say := range []string{"a_windows.go:6: os.Chmod", "not read, no system builds it: b.go", "undecided at go"} {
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
			"func F(f *os.File, b box) { _ = f.Chmod(0); _ = b.Sys }\n",
	})
	var out, errs bytes.Buffer
	if _, err := judge(t.Context(), dir, []string{"./..."}, decisions(t), &out, &errs); err != nil {
		t.Fatal(err)
	}
	want := []string{"a.go os.File.Chmod", "a.go os.ProcAttr", "a.go os.ProcAttr.Sys", "a.go os/user.*"}
	if got := rows(out.String()); !slices.Equal(got, want) {
		t.Errorf("refused %q, want %q", got, want)
	}
}

// A module that does not type is an error, not a pass.
func TestUnreadableModuleIsNoPass(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{"a.go": "package a\n\nfunc F() { missing() }\n"})
	var out, errs bytes.Buffer
	if code := Run(t.Context(), []string{"-C", dir}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "missing") {
		t.Errorf("exit %d, stderr %q: want 1 and the type error", code, errs.String())
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"",
		"os.* allow it is fine\n",
		"os.Chmod ban use something else\n",
		"os.Chmod allow\n",
		"os.Chmod allow why\nos.Chdir allow why\n",
		"os.Chmod allow why\nos.Chmod allow why\n",
	} {
		if _, err := parse(text); err == nil {
			t.Errorf("parse(%q) took it", text)
		}
	}
}
