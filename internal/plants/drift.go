package plants

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/birdtable/hatch/layers"
)

// gostd is depguard's name for every standard package at once.
const gostd = "$gostd"

// guard is one depguard rule of the lint file, as far as the layer rows are held to it.
type guard struct {
	name   string
	files  []string
	strict bool
	allow  []string
}

// guards reads the depguard rules of the lint file, sorted by name.
func guards(cfg []byte) ([]guard, error) {
	var c struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]struct {
						Files    []string `yaml:"files"`
						ListMode string   `yaml:"list-mode"`
						Allow    []string `yaml:"allow"`
					} `yaml:"rules"`
				} `yaml:"depguard"`
			} `yaml:"settings"`
		} `yaml:"linters"`
	}
	if err := yaml.Unmarshal(cfg, &c); err != nil {
		return nil, err
	}
	var out []guard
	for name, r := range c.Linters.Settings.Depguard.Rules {
		out = append(out, guard{name: name, files: r.Files, strict: r.ListMode == "strict", allow: r.Allow})
	}
	slices.SortFunc(out, func(a, b guard) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// codeRule says whether g holds the non-test files of the package at path: a strict rule whose files are
// that folder's glob and not the tests.
func codeRule(g guard, path string) bool {
	return g.strict && slices.Equal(g.files, []string{"**/" + path + "/**", "!$test"})
}

// testsRule says whether g holds the test files of the package at path: a strict rule that also covers the
// tests of that folder's glob, or a strict rule named layers-<path>-tests.
func testsRule(g guard, path string) bool {
	return g.strict && (slices.Equal(g.files, []string{"**/" + path + "/**"}) || g.name == "layers-"+path+"-tests")
}

// importPath is the import path of the module's package at rel: "." is the module itself, and a pattern
// "folder/..." is the folder, which a depguard allow of the folder covers with what is below it.
func importPath(module, rel string) string {
	rel = strings.TrimSuffix(rel, "/...")
	if rel == "." || rel == "" {
		return module
	}
	return module + "/" + rel
}

// drift is what the layer rows and their depguard rules say differently. A row is paired, package by package,
// with the strict rules that hold that package's folder by their files, not by their names. Beside the row's
// own packages, a tests rule may allow the stand-ins and test packages of the table, and an allow of a
// library or of $gostd is not read: the rows' may and std are what is compared. A row with no rule and a rule
// with no row say nothing. Each line names the layer, the rule and the one import.
func drift(t *layers.Table, gs []guard) []string {
	var out []string
	aside := map[string]bool{} // packages of the table a tests rule may allow beside the row's may
	for _, r := range t.Rows {
		if r.Kind == layers.KindStandIn || r.Kind == layers.KindTests {
			for _, p := range r.Packages {
				aside[importPath(t.Module, p)] = true
			}
		}
	}
	for _, r := range t.Rows {
		own := map[string]bool{}
		for _, p := range r.Packages {
			own[importPath(t.Module, p)] = true
		}
		var mayWant []string
		for _, m := range r.May {
			mayWant = append(mayWant, importPath(t.Module, m))
		}
		for _, p := range r.Packages {
			if p == "." {
				continue
			}
			for _, g := range gs {
				isCode, isTests := codeRule(g, p), testsRule(g, p)
				if !isCode && !isTests {
					continue
				}
				skip := own
				if isTests {
					skip = map[string]bool{}
					for k := range own {
						skip[k] = true
					}
					for k := range aside {
						skip[k] = true
					}
				}
				out = append(out, compare(r, g, mayWant, t.Module, skip)...)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// compare is the lines on which row r's may and std and rule g's allow list differ.
func compare(r layers.Row, g guard, mayWant []string, module string, skip map[string]bool) []string {
	var mod, std []string
	every := false
	for _, a := range g.allow {
		a = strings.TrimSuffix(a, "$")
		switch {
		case a == gostd:
			every = true
		case a == module || strings.HasPrefix(a, module+"/"):
			if !skip[a] {
				mod = append(mod, a)
			}
		case !strings.Contains(strings.SplitN(a, "/", 2)[0], ".") && !strings.HasPrefix(a, "$"):
			std = append(std, a)
		}
	}
	var out []string
	side := func(kind string, want, got []string) {
		for _, w := range want {
			if !slices.Contains(got, w) {
				out = append(out, fmt.Sprintf("layers: the layer %s lists %s %s in its row and the allow list of the depguard rule %s does not", r.Layer, kind, w, g.name))
			}
		}
		for _, w := range got {
			if !slices.Contains(want, w) {
				out = append(out, fmt.Sprintf("layers: the allow list of the depguard rule %s allows %s %s and the row of the layer %s does not list it", g.name, kind, w, r.Layer))
			}
		}
	}
	var want []string
	for _, w := range mayWant {
		if !skip[w] {
			want = append(want, w)
		}
	}
	side("the package", want, mod)
	switch {
	case !every:
		side("the standard package", r.Std, std)
	case r.Kind == layers.KindPure:
		out = append(out, fmt.Sprintf("layers: the layer %s is a pure row and the depguard rule %s allows $gostd, which allows every standard package, not the row's std", r.Layer, g.name))
	}
	return out
}
