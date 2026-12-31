package oscalls

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withDependency is a module of one file that imports example.test/dep, a module outside it made of
// files.
func withDependency(t *testing.T, imports string, files map[string]string) module {
	t.Helper()
	dep := plant(t, files)
	put(t, dep, "go.mod", "module example.test/dep\n\ngo 1.27.4\n")
	dir := plant(t, map[string]string{"a.go": "package a\n\nimport (\n\t\"os\"\n\n" + imports + "\n)\n\nvar _ = os.Chdir\n"})
	at, err := filepath.Rel(dir, dep)
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "go.mod", "module plant\n\ngo 1.27.4\n\nrequire example.test/dep v0.0.0\n\nreplace example.test/dep => "+filepath.ToSlash(at)+"\n")
	return module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}
}

func TestADependencyThatDoesNotTypeIsNoPass(t *testing.T) {
	t.Parallel()
	const broken = "package bad\n\nvar X Missing\n"
	for name, c := range map[string]struct {
		imports string
		files   map[string]string
	}{
		"imported":                 {`_ "example.test/dep/bad"`, map[string]string{"bad/bad.go": broken}},
		"imported through another": {`_ "example.test/dep/mid"`, map[string]string{"bad/bad.go": broken, "mid/mid.go": "package mid\n\nimport _ \"example.test/dep/bad\"\n"}},
		"an import nothing uses":   {`_ "example.test/dep/bad"`, map[string]string{"bad/bad.go": "package bad\n\nimport \"strings\"\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			_, err := judge(t.Context(), withDependency(t, c.imports, c.files), decisions(t), &out, &errs)
			if err == nil || !strings.Contains(err.Error(), "loading a dependency") {
				t.Errorf("error %v: want the dependency's", err)
			}
		})
	}
}

func TestADependencyIsTypedByItsDeclarations(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]map[string]string{
		// each needs its body kept, or its import's only use goes with the body
		"bodies": {"bad/bad.go": "package bad\n\nimport (\n\t\"strings\"\n\tb \"bytes\"\n)\n\n" +
			"func init() {}\n\nfunc G[T any](v T) T { return v }\n\nfunc F() { _, _ = strings.ToUpper, b.ToUpper }\n"},
		"a file cgo builds": {
			"bad/cgo.go": "//go:build cgo\n\npackage bad\n\ntype T = int\n",
			"bad/bad.go": "package bad\n\nvar X T\n",
		},
		"an import of one cgo builds": {
			"low/cgo.go": "//go:build cgo\n\npackage low\n\ntype T = int\n",
			"low/low.go": "package low\n\nvar X T\n",
			"bad/bad.go": "package bad\n\nimport \"example.test/dep/low\"\n\nvar Y = low.Gone\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out, errs bytes.Buffer
			if _, err := judge(t.Context(), withDependency(t, `_ "example.test/dep/bad"`, files), decisions(t), &out, &errs); err != nil {
				t.Fatal(err)
			}
			if want := []string{"a.go os.Chdir"}; !slices.Equal(rows(out.String()), want) {
				t.Errorf("%q, want %q", rows(out.String()), want)
			}
		})
	}
}
