package words

import (
	"slices"
	"testing"
)

func TestASystemsPathBesideASlashIsAHit(t *testing.T) {
	t.Parallel()
	all, err := table(builtinWords, []byte("slash-root | slash | example.com/m/model.Root | convert | model | kept with slashes | model.NewRoot\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		body string
		want []int
	}{
		"equality":               {"p := filepath.Join(a, a)\n_ = p == \"x/y\"", []int{5}},
		"a switch":               {"p, _ := os.Getwd()\nswitch p {\ncase \"/x\":\n}", []int{5}},
		"a strings call":         {"p := t.TempDir()\n_ = strings.HasSuffix(p, \"x/y\")", []int{5}},
		"a map written":          {"m := map[string]int{\"x/y\": 1}\n_ = m[filepath.Dir(a)]", []int{5}},
		"a map given":            {"m := map[string]int{}\nm[\"x/y\"] = 1\n_ = m[filepath.Clean(a)]", []int{6}},
		"turned first":           {"p := filepath.ToSlash(filepath.Join(a, a))\n_ = p == \"x/y\"", nil},
		"turned after":           {"p := filepath.Join(a, a)\np = filepath.ToSlash(p)\n_ = p == \"x/y\"", nil},
		"the text turned":        {"p := filepath.Join(a, a)\n_ = p == filepath.FromSlash(\"x/y\")", nil},
		"turned by hand":         {"p := t.TempDir()\n_ = strings.ReplaceAll(p, \"x\\\\\", \"/\")", nil},
		"before it is one":       {"p := a\n_ = strings.HasPrefix(p, \"~/\")\np = filepath.Join(a, p)", nil},
		"testkit's folder":       {"p := testkit.TempDir(t)\n_ = p == \"x/y\"", []int{5}},
		"testkit's temp":         {"p := testkit.SystemTemp()\n_ = p == \"x/y\"", []int{5}},
		"more values than names": {"p := 1, 2\n_ = p", nil},
		"turned by hand first":   {"p := filepath.Join(a, a)\np = strings.ReplaceAll(p, \"\\\\\", \"/\")\n_ = p == \"x/y\"", nil},
		"another replace":        {"p := filepath.Join(a, a)\np = strings.ReplaceAll(p, \"a\", \"b\")\n_ = p == \"x/y\"", []int{6}},
		"no slash":               {"p := filepath.Join(a, a)\n_ = p == \"x\"", nil},
		"a conversion":           {"_ = model.Root(a)", []int{4}},
	} {
		src := "package p\nimport (\"os\"; \"path/filepath\"; \"strings\"; \"testing\"; \"example.com/m/model\"; testkit \"github.com/birdtable/go-testkit\")\nfunc f(t *testing.T, a string) {\n" + tc.body + "\n}\n"
		f, perr := parseGo("p/a.go", []byte(src))
		if perr != nil {
			t.Fatal(name, perr)
		}
		hits, _ := scanGo(all, []goFile{f})
		var got []int
		for _, h := range hits {
			if h.id == "path-compared" || h.id == "slash-root" {
				got = append(got, h.line)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: hits on lines %v, want %v (%+v)", name, got, tc.want, hits)
		}
	}
}
