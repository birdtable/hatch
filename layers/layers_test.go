package layers_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/hatch/layers"
)

// good is a table that holds together: every key the package reads, a pattern with a carve, a stand-in,
// a pure row, owners with alsos and a within, and a program.
const good = `module: example.com/shop
about: The shop's layers.
renders:
  doc: docs/layers.md
  lint: .golangci.yml
  lint-base: lint/base.yml
  lint-project: lint/project.yml
layers:
  - layer: entry
    kind: edge
    packages: [cmd/shop]
    may: [internal/app, internal/store, internal/clock]
    holds: the program's main
    why: only the entry wires the program
  - layer: app
    kind: pure
    packages: [internal/app]
    may: [internal/domain/..., internal/money]
    std: [errors, fmt, strings]
    holds: the use cases
    why: the use cases reach the world through their ports
  - layer: domain
    kind: pure
    patterns: [internal/domain/...]
    carves: [internal/domain/legacy]
    std: [errors]
    holds: the model
    why: the model imports nothing of the program
  - layer: legacy
    kind: host
    packages: [internal/domain/legacy, internal/store, internal/clock]
    holds: the adapters
    why: an adapter is imported by the entry alone
  - layer: money
    kind: pure
    packages: [internal/money]
    std: []
    holds: amounts
    why: amounts are plain values
  - layer: fakes
    kind: stand-in
    packages: [internal/fakes]
    may: [internal/app]
    holds: the stand-ins
    why: a stand-in is imported from tests alone
  - layer: checks
    kind: tests
    packages: [internal/archtest]
    holds: the repository's own tests
    why: tests import what they hold
effects:
  why: the world is reached from an edge or an adapter
  packages: [os, net, os/exec, time$]
  calls: [time.Now]
external:
  - path: example.com/db
    owner: internal/store
    also:
      - owner: internal/clock
        until: SHOP-12
      - owner: internal/archtest
        why: the repository's test opens a database
        files: [tests]
  - path: example.com/db/driver
    owner: internal/clock
    within: [internal/domain/...]
  - path: example.com/decimal
    owner: internal/money
    pure: true
    replaces: [example.com/olddecimal]
  - path: example.com/unused
    why: weighed and not taken
programs:
  - program: git
    adapter: internal/store
  - program: ssh-keygen
    adapter: internal/clock
    file: keys.go
`

func parse(t *testing.T, data string, opts ...layers.Option) *layers.Table {
	t.Helper()
	tab, err := layers.Parse([]byte(data), opts...)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return tab
}

// TestAGoodTableIsReadAsWritten: each key of the table is read into its field, in the order written.
func TestAGoodTableIsReadAsWritten(t *testing.T) {
	tab := parse(t, good)
	if tab.Module != "example.com/shop" || tab.About != "The shop's layers." {
		t.Errorf("module %q, about %q", tab.Module, tab.About)
	}
	if tab.DocFile != "docs/layers.md" || tab.LintFile != ".golangci.yml" || tab.LintBase != "lint/base.yml" || tab.LintProject != "lint/project.yml" {
		t.Errorf("renders %q %q %q %q", tab.DocFile, tab.LintFile, tab.LintBase, tab.LintProject)
	}
	var names []string
	for _, r := range tab.Rows {
		names = append(names, r.Layer)
	}
	if want := []string{"entry", "app", "domain", "legacy", "money", "fakes", "checks"}; !slices.Equal(names, want) {
		t.Errorf("rows %v, want %v", names, want)
	}
	if r := tab.Rows[4]; r.Std == nil || len(r.Std) != 0 {
		t.Errorf("a pure row's empty std is %#v, want an empty list", r.Std)
	}
	if tab.EffectsWhy == "" || !slices.Equal(tab.EffectCalls, []string{"time.Now"}) {
		t.Errorf("effects why %q, calls %v", tab.EffectsWhy, tab.EffectCalls)
	}
	db := tab.External[0]
	if a := db.Also[0]; a.Owner != "internal/clock" || a.Until != "SHOP-12" || a.Why != "" || a.Files != nil || !slices.Equal(db.Also[1].Files, []string{layers.TestsOnly}) {
		t.Errorf("alsos %+v", db.Also)
	}
	if d := tab.External[2]; !d.Pure || !slices.Equal(d.Replaces, []string{"example.com/olddecimal"}) {
		t.Errorf("decimal %+v", d)
	}
	if !slices.Equal(tab.ProgramAdapters(), []string{"internal/store", "internal/clock"}) || tab.Programs[1].File != "keys.go" {
		t.Errorf("programs %+v", tab.Programs)
	}
}

// TestASelfContradictingTableIsRefusedNamingEachFault (behaviour 1): a table that contradicts itself is
// refused with ErrTable, and the error names each fault, every one of them, not the first alone.
func TestASelfContradictingTableIsRefusedNamingEachFault(t *testing.T) {
	for _, tc := range []struct {
		name, from, to string
		want           []string
	}{
		{"a package in two rows", "packages: [internal/money]\n", "packages: [internal/money, internal/app]\n",
			[]string{"internal/app is in layer app and in layer money"}},
		{"a may of no layer", "may: [internal/app, internal/store, internal/clock]", "may: [internal/app, internal/nowhere]",
			[]string{"layer entry may import internal/nowhere, which is in no layer"}},
		{"an unknown kind", "kind: edge", "kind: gateway",
			[]string{`kind "gateway" is not one of pure, edge, host, stand-in, tests`}},
		{"std on a row that is not pure", "    holds: the program's main", "    std: [os]\n    holds: the program's main",
			[]string{"layer entry: a pure layer, and only a pure layer, lists its standard packages in std"}},
		{"a pure row with no std", "    std: []\n", "",
			[]string{"layer money: a pure layer, and only a pure layer"}},
		{"a layer written twice", "  - layer: checks", "  - layer: app",
			[]string{"layer app is written twice"}},
		{"a row with no package", "    packages: [internal/archtest]\n", "",
			[]string{"layer checks holds no package and none is pending for it"}},
		{"an owner of no layer", "owner: internal/store", "owner: internal/gone",
			[]string{"example.com/db is owned by internal/gone, which is in no layer"}},
		{"an also of no layer", "      - owner: internal/clock\n        until", "      - owner: internal/gone\n        until",
			[]string{"example.com/db has the other owner internal/gone, which is in no layer"}},
		{"a within that is a package", "within: [internal/domain/...]", "within: [internal/app]",
			[]string{"example.com/db/driver may be imported within internal/app, which is no pattern of a layer"}},
		{"a library with no owner and no why", "    why: weighed and not taken\n", "",
			[]string{"example.com/unused: a library with no owner says why"}},
		{"an unknown key", "    holds: amounts", "    holds: amounts\n    colour: blue",
			[]string{"colour is not a key of a row"}},
		{"a missing key", "    why: amounts are plain values\n", "",
			[]string{"a row is missing why"}},
		{"a lint base with no project", "  lint-project: lint/project.yml\n", "",
			[]string{"renders: lint-base and lint-project are named together"}},
		{"two faults at once", "kind: edge", "kind: gateway\n    colour: blue",
			[]string{`kind "gateway"`, "colour is not a key of a row"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(good, tc.from) {
				t.Fatalf("the good table holds no %q", tc.from)
			}
			_, err := layers.Parse([]byte(strings.Replace(good, tc.from, tc.to, 1)))
			if !errors.Is(err, layers.ErrTable) {
				t.Fatalf("Parse = %v, want ErrTable", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the error does not name %q:\n%v", w, err)
				}
			}
		})
	}
}

// TestTheReaderTakesOneMappingWrittenPlainly: the file is one YAML mapping, with no key twice, no anchor
// or alias, and each value of the shape its key reads; anything else is refused with ErrTable.
func TestTheReaderTakesOneMappingWrittenPlainly(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"empty", "", "the file is empty"},
		{"not a mapping", "- a\n- b\n", "not a mapping"},
		{"two documents", good + "---\nmodule: x\n", "more than one document"},
		{"a key twice", strings.Replace(good, "about:", "module: again\nabout:", 1), "module is written twice"},
		{"an anchor", strings.Replace(good, "std: [errors]\n", "std: &s [errors]\n", 1), "an anchor or an alias is not read"},
		{"a merge key", strings.Replace(good, "  - layer: checks\n", "  - <<: {holds: x}\n    layer: checks\n", 1), "<< is not a key of a row"},
		{"a list that is text", strings.Replace(good, "may: [internal/app]", "may: internal/app", 1), "may is not a list"},
		{"text that is a list", strings.Replace(good, "holds: amounts", "holds: [amounts]", 1), "holds is not text"},
		{"a null item", strings.Replace(good, "std: [errors]\n", "std: [errors, ~]\n", 1), "an item of std is not text"},
		{"pure that is not a bool", strings.Replace(good, "pure: true", "pure: yes please", 1), "pure is not true or false"},
		{"layers not a list", strings.Replace(good, "layers:\n", "layers: none\nx:\n", 1), "layers is not a list of rows"},
		{"no module", strings.Replace(good, "module: example.com/shop\n", "", 1), "the table is missing module"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := layers.Parse([]byte(tc.data))
			if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = %v, want ErrTable naming %q", err, tc.want)
			}
		})
	}
}

// TestAPackageMayImportItsOwnItsRowsListAndAStandInFromTestsOnly (behaviour 2): a package may import its
// own package and what its row's may names, a package below a pattern there included, and a stand-in from
// a test file alone. A sibling of its row, a package no row holds, and anything from a package no row holds,
// are refused.
func TestAPackageMayImportItsOwnItsRowsListAndAStandInFromTestsOnly(t *testing.T) {
	tab := parse(t, good)
	for _, tc := range []struct {
		from, to string
		test     bool
		want     bool
	}{
		{"internal/app", "internal/app", false, true},
		{"cmd/shop", "internal/app", false, true},
		{"internal/app", "internal/domain/order", false, true},
		{"internal/app", "internal/domain/order/line", false, true},
		{"internal/app", "internal/domain", false, false},
		{"internal/app", "internal/store", false, false},
		{"internal/app", "internal/fakes", false, false},
		{"internal/app", "internal/fakes", true, true},
		{"internal/store", "internal/clock", false, false},
		{"internal/store", "internal/clock", true, false},
		{"internal/nowhere", "internal/app", true, false},
		{"internal/domain/order", "internal/domain/order", false, true},
		{"internal/domain/order", "internal/domain/cart", false, false},
	} {
		if got := tab.May(tc.from, tc.to, tc.test); got != tc.want {
			t.Errorf("May(%s, %s, test %v) = %v, want %v", tc.from, tc.to, tc.test, got, tc.want)
		}
	}
	if got := tab.StandIns(); !slices.Equal(got, []string{"internal/fakes"}) {
		t.Errorf("StandIns = %v", got)
	}
}

// TestALibraryIsOwnedByItsLongestPathAndADollarEffectOnlyByItself (behaviour 3): Owner takes the library
// whose path is the longest that is the import or a folder above it, never a path that only begins like
// one; an effect holds the packages below it, and one written with $ holds itself alone.
func TestALibraryIsOwnedByItsLongestPathAndADollarEffectOnlyByItself(t *testing.T) {
	tab := parse(t, good)
	for imp, want := range map[string]string{
		"example.com/db":             "example.com/db",
		"example.com/db/sql":         "example.com/db",
		"example.com/db/driver":      "example.com/db/driver",
		"example.com/db/driver/pg":   "example.com/db/driver",
		"example.com/dbx":            "",
		"example.com/decimal/format": "example.com/decimal",
		"example.org/db":             "",
	} {
		e, ok := tab.Owner(imp)
		if ok != (want != "") || e.Path != want {
			t.Errorf("Owner(%s) = %q, %v; want %q", imp, e.Path, ok, want)
		}
	}
	for imp, want := range map[string]bool{
		"os": true, "os/exec": true, "os/user": true, "net/http": true, "osx": false,
		"time": true, "time/tzdata": false, "strings": false,
	} {
		if got := tab.Effect(imp); got != want {
			t.Errorf("Effect(%s) = %v, want %v", imp, got, want)
		}
	}
}

// TestAPureLayerTakesExactlyItsStdList (behaviour 4): a non-test file of a pure row may import its row's
// standard packages, each exactly, and a pure library its package owns; a package beside a listed one, below
// it, a library it does not own and one that is not pure are refused. A package of another row is not held.
func TestAPureLayerTakesExactlyItsStdList(t *testing.T) {
	tab := parse(t, good)
	for _, tc := range []struct {
		pkg, imp string
		want     bool
	}{
		{"internal/app", "fmt", true},
		{"internal/app", "strings", true},
		{"internal/app", "strconv", false},
		{"internal/app", "errors/x", false},
		{"internal/domain/order", "errors", true},
		{"internal/domain/order", "fmt", false},
		{"internal/money", "example.com/decimal", true},
		{"internal/money", "example.com/decimal/format", true},
		{"internal/money", "errors", false},
		{"internal/app", "example.com/decimal", false},
		{"internal/domain/order", "example.com/db/driver", false},
		{"internal/store", "os", true},
		{"internal/nowhere", "os", true},
	} {
		if got := tab.PureMay(tc.pkg, tc.imp); got != tc.want {
			t.Errorf("PureMay(%s, %s) = %v, want %v", tc.pkg, tc.imp, got, tc.want)
		}
	}
	// A library the pure package owns that is not pure is refused: owning it is not enough.
	owned := parse(t, strings.Replace(good, "  - path: example.com/unused\n", "  - path: example.com/ledger\n    owner: internal/money\n  - path: example.com/unused\n", 1))
	if owned.PureMay("internal/money", "example.com/ledger") {
		t.Error("PureMay(internal/money, example.com/ledger) = true for a library it owns that is not pure, want false")
	}
	if !owned.PureMay("internal/money", "example.com/decimal") {
		t.Error("PureMay(internal/money, example.com/decimal) = false beside the other library, want true")
	}
}

// TestAPatternHoldsEveryPackageBelowItsFolderButNotTheFolder (behaviour 6): a pattern holds each package
// below its folder at any depth, never the folder or a name that only begins like it; a row that lists a
// package holds it whatever the order of the rows, when the pattern's row carves it; a package below a
// pattern may be an owner; and a pattern of the wrong shape, two that overlap, and one that holds a listed
// package its row does not carve, are refused.
func TestAPatternHoldsEveryPackageBelowItsFolderButNotTheFolder(t *testing.T) {
	for pkg, want := range map[string]bool{
		"internal/domain/order": true, "internal/domain/a/b/c": true,
		"internal/domain": false, "internal/domainx/order": false, "internal": false,
	} {
		if got := layers.Under("internal/domain/...", pkg); got != want {
			t.Errorf("Under(internal/domain/..., %s) = %v, want %v", pkg, got, want)
		}
	}
	if layers.Under("internal/domain", "internal/domain/order") {
		t.Error("a name that is no pattern holds a package")
	}
	if !layers.IsPattern("a/...") || layers.IsPattern("a") || layers.Folder("a/b/...") != "a/b" {
		t.Error("IsPattern or Folder misreads a pattern")
	}

	tab := parse(t, good)
	if r := tab.RowOf("internal/domain/legacy"); r == nil || r.Layer != "legacy" {
		t.Errorf("the carved package is in %v, want legacy", r)
	}
	if r := tab.RowOf("internal/domain/order/line"); r == nil || r.Layer != "domain" {
		t.Errorf("a package below the pattern is in %v, want domain", r)
	}
	if r := tab.RowOf("internal/domain"); r != nil {
		t.Errorf("the pattern's folder is in %s, want no row", r.Layer)
	}
	// The listing row first, then the pattern's row: the order does not change who holds the package.
	moved := strings.Replace(good, "  - layer: legacy\n    kind: host\n    packages: [internal/domain/legacy, internal/store, internal/clock]\n    holds: the adapters\n    why: an adapter is imported by the entry alone\n", "", 1)
	moved = strings.Replace(moved, "  - layer: domain\n", "  - layer: legacy\n    kind: host\n    packages: [internal/domain/legacy, internal/store, internal/clock]\n    holds: the adapters\n    why: an adapter is imported by the entry alone\n  - layer: domain\n", 1)
	if r := parse(t, moved).RowOf("internal/domain/legacy"); r == nil || r.Layer != "legacy" {
		t.Errorf("with the rows swapped the carved package is in %v, want legacy", r)
	}
	owned := strings.Replace(good, "owner: internal/clock\n    within", "owner: internal/domain/order\n    within", 1)
	if e, _ := parse(t, owned).Owner("example.com/db/driver"); e.Owner != "internal/domain/order" {
		t.Errorf("a package below a pattern does not own a library: %+v", e)
	}

	for _, tc := range []struct{ name, from, to, want string }{
		{"no wildcard", "patterns: [internal/domain/...]", "patterns: [internal/domain]", `pattern "internal/domain" is not of the shape folder/...`},
		{"no folder", "patterns: [internal/domain/...]", "patterns: [/...]", `pattern "/..." is not of the shape folder/...`},
		{"two wildcards", "patterns: [internal/domain/...]", "patterns: [internal/.../...]", "is not of the shape folder/..."},
		{"overlapping", "patterns: [internal/domain/...]", "patterns: [internal/domain/..., internal/domain/sub/...]", "hold the same packages"},
		{"not carved", "    carves: [internal/domain/legacy]\n", "", "internal/domain/legacy is in layer legacy, and pattern internal/domain/... of layer domain holds it"},
		{"carving what no row lists", "carves: [internal/domain/legacy]", "carves: [internal/domain/legacy, internal/domain/ghost]", "layer domain carves internal/domain/ghost, which no layer lists"},
		{"carving outside the pattern", "carves: [internal/domain/legacy]", "carves: [internal/domain/legacy, internal/store]", "layer domain carves internal/store, which none of its patterns holds"},
		{"a pattern as a package", "packages: [internal/money]", "packages: [internal/money, internal/cash/...]", "package internal/cash/... is a pattern"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := layers.Parse([]byte(strings.Replace(good, tc.from, tc.to, 1)))
			if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = %v, want ErrTable naming %q", err, tc.want)
			}
		})
	}
}

// TestLibrariesAndTheirOtherOwners (behaviour 11, the table's half): a library written twice is refused; an
// also names exactly one of until or why, neither blank, in any token; an also with files is narrowed to
// them, and one without keeps its whole folder and is a line of WideAlsos; files out of form are refused.
func TestLibrariesAndTheirOtherOwners(t *testing.T) {
	tab := parse(t, good)
	if got := tab.WideAlsos(); !slices.Equal(got, []string{"wide: internal/clock may import example.com/db in every file of its folder; its also names no files"}) {
		t.Errorf("WideAlsos = %q", got)
	}
	db := tab.External[0]
	if !db.AlsoOwner("internal/clock") || db.AlsoOwner("internal/store") {
		t.Error("AlsoOwner misreads the alsos")
	}
	if d := tab.External[1]; !d.WithinPattern("internal/domain/order") || d.WithinPattern("internal/domain") {
		t.Error("WithinPattern misreads the within")
	}
	const also = "        until: SHOP-12\n"
	for _, tc := range []struct{ name, from, to, want string }{
		{"written twice", "  - path: example.com/unused\n", "  - path: example.com/db\n    why: again\n  - path: example.com/unused\n", "external: example.com/db is listed twice"},
		{"both", also, also + "        why: and a reason\n", "also internal/clock names an until or a why, one of the two"},
		{"neither", also, "", "also internal/clock names an until or a why, one of the two"},
		{"blank until", also, "        until: \" \"\n", "also internal/clock has a blank until or why"},
		{"blank why", also, "        until: SHOP-12\n        why: \"\"\n", "also internal/clock has a blank until or why"},
		{"files empty", "files: [tests]", "files: []", "the files of also internal/archtest are a list of file names or tests"},
		{"files text", "files: [tests]", "files: tests", "the files of also internal/archtest are a list of file names or tests"},
		{"files a path", "files: [tests]", "files: [sub/a.go]", `hold "sub/a.go"`},
		{"files a glob", "files: [tests]", "files: [\"*.go\"]", `hold "*.go"`},
		{"files not Go", "files: [tests]", "files: [a.txt]", `hold "a.txt"`},
		{"files bare .go", "files: [tests]", "files: [.go]", `hold ".go"`},
		{"files twice", "files: [tests]", "files: [a.go, a.go]", `hold "a.go"`},
		{"files a number", "files: [tests]", "files: [7]", `hold "7"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(good, tc.from) {
				t.Fatalf("the good table holds no %q", tc.from)
			}
			_, err := layers.Parse([]byte(strings.Replace(good, tc.from, tc.to, 1)))
			if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = %v, want ErrTable naming %q", err, tc.want)
			}
		})
	}
	narrowed := parse(t, strings.Replace(good, "files: [tests]", "files: [tests, open.go]", 1))
	if got := narrowed.External[0].Also[1].Files; !slices.Equal(got, []string{layers.TestsOnly, "open.go"}) {
		t.Errorf("files = %v", got)
	}
}

// TestProgramsAreHeldToTheirAdapters (behaviour 15, the table's half): a program is named once, by a name
// that cannot start a rule of its own in a lint file, its adapter is a package of a host row, and its file is
// a plain non-test .go file name.
func TestProgramsAreHeldToTheirAdapters(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"named twice", "program: ssh-keygen", "program: git", "program git is named twice"},
		{"a name with a colon", "program: ssh-keygen", "program: \"a: b\"", `program "a: b" is not a name of the shape`},
		{"an upper case name", "program: ssh-keygen", "program: Git", `program "Git" is not a name of the shape`},
		{"an adapter not a host", "adapter: internal/store", "adapter: internal/app", "program git: its adapter internal/app is not a package of a host layer"},
		{"an adapter of no row", "adapter: internal/store", "adapter: internal/gone", "its adapter internal/gone is not a package of a host layer"},
		{"a test file", "file: keys.go", "file: keys_test.go", `file "keys_test.go" is no plain non-test .go file name`},
		{"a path", "file: keys.go", "file: sub/keys.go", `file "sub/keys.go" is no plain`},
		{"a brace", "file: keys.go", "file: \"{a,b}.go\"", "is no plain"},
		{"upper case", "file: keys.go", "file: Keys.go", "is no plain"},
		{"a dot first", "file: keys.go", "file: .keys.go", "is no plain"},
		{"empty", "file: keys.go", "file: \"\"", `file "" is no plain`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := layers.Parse([]byte(strings.Replace(good, tc.from, tc.to, 1)))
			if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = %v, want ErrTable naming %q", err, tc.want)
			}
		})
	}
}

// TestExtraKeysAreHandedBackUnread: a key the caller names with Extra, at the top, in renders or in a row,
// is taken and handed back as written; the same key unnamed is refused, and an Extra that names a key the
// table reads, or a place no extra key may be, is ErrOption.
func TestExtraKeysAreHandedBackUnread(t *testing.T) {
	data := strings.Replace(good, "module: example.com/shop\n", "module: example.com/shop\ngalaxy:\n  arms: [a, b]\n", 1)
	data = strings.Replace(data, "  doc: docs/layers.md\n", "  doc: docs/layers.md\n  poster: docs/poster.svg\n", 1)
	data = strings.Replace(data, "    holds: amounts\n", "    holds: amounts\n    colour: green\n", 1)
	if _, err := layers.Parse([]byte(data)); !errors.Is(err, layers.ErrTable) ||
		!strings.Contains(err.Error(), "galaxy is not a key of the table") ||
		!strings.Contains(err.Error(), "poster is not a key of renders") ||
		!strings.Contains(err.Error(), "colour is not a key of a row") {
		t.Fatalf("unnamed extra keys: %v", err)
	}
	tab := parse(t, data, layers.Extra("galaxy", "renders.poster"), layers.Extra("layers.colour"))
	if g := tab.Extra("galaxy"); g == nil || len(g.Content) != 2 || g.Content[0].Value != "arms" {
		t.Errorf("galaxy = %+v", g)
	}
	if p := tab.Extra("renders.poster"); p == nil || p.Value != "docs/poster.svg" {
		t.Errorf("renders.poster = %+v", p)
	}
	if c := tab.Rows[4].Extra("colour"); c == nil || c.Value != "green" || tab.Rows[3].Extra("colour") != nil {
		t.Errorf("colour = %+v", c)
	}
	if tab.Extra("nebula") != nil {
		t.Error("a key the table does not hold is handed back")
	}
	for _, key := range []string{"module", "renders.lint", "layers.may", "also.colour", "layers.", "a.b.c", ""} {
		if _, err := layers.Parse([]byte(good), layers.Extra(key)); !errors.Is(err, layers.ErrOption) {
			t.Errorf("Extra(%q): %v, want ErrOption", key, err)
		}
	}
}

// narrowed is good with a key of the caller's own in one library row and in one program row; the other rows
// hold none.
func narrowed() string {
	data := strings.Replace(good, "    owner: internal/store\n", "    owner: internal/store\n    tier: gold\n", 1)
	return strings.Replace(data, "    adapter: internal/store\n", "    adapter: internal/store\n    sandbox: strict\n", 1)
}

// TestALibraryRowHandsBackItsExtraKey: a key named as external.<name> is handed back by its own row, and a
// row without it gives nil.
func TestALibraryRowHandsBackItsExtraKey(t *testing.T) {
	t.Parallel()
	tab := parse(t, narrowed(), layers.Extra("external.tier", "programs.sandbox"))
	if v := tab.External[0].Extra("tier"); v == nil || v.Value != "gold" {
		t.Errorf("tier of %s = %+v, want gold", tab.External[0].Path, v)
	}
	if v := tab.External[1].Extra("tier"); v != nil {
		t.Errorf("tier of %s = %+v, want nil", tab.External[1].Path, v)
	}
}

// TestAProgramRowHandsBackItsExtraKey: a key named as programs.<name> is handed back by its own row, and a
// row without it gives nil.
func TestAProgramRowHandsBackItsExtraKey(t *testing.T) {
	t.Parallel()
	tab := parse(t, narrowed(), layers.Extra("external.tier", "programs.sandbox"))
	if v := tab.Programs[0].Extra("sandbox"); v == nil || v.Value != "strict" {
		t.Errorf("sandbox of %s = %+v, want strict", tab.Programs[0].Name, v)
	}
	if v := tab.Programs[1].Extra("sandbox"); v != nil {
		t.Errorf("sandbox of %s = %+v, want nil", tab.Programs[1].Name, v)
	}
}

// TestALibraryRowRefusesAKeyNotNamed: a key is refused in a library row unless it is named for that place.
func TestALibraryRowRefusesAKeyNotNamed(t *testing.T) {
	t.Parallel()
	_, err := layers.Parse([]byte(narrowed()), layers.Extra("layers.tier", "programs.tier", "programs.sandbox"))
	if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), "tier is not a key of a library") {
		t.Fatalf("Parse = %v, want ErrTable naming tier", err)
	}
}

// TestAProgramRowRefusesAKeyNotNamed: a key is refused in a program row unless it is named for that place.
func TestAProgramRowRefusesAKeyNotNamed(t *testing.T) {
	t.Parallel()
	_, err := layers.Parse([]byte(narrowed()), layers.Extra("layers.sandbox", "external.sandbox", "external.tier"))
	if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), "sandbox is not a key of a program") {
		t.Fatalf("Parse = %v, want ErrTable naming sandbox", err)
	}
}

// TestALibraryKeyTheTableReadsIsRefused: external.<name> of a key Parse reads itself is ErrOption.
func TestALibraryKeyTheTableReadsIsRefused(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"external.path", "external.also"} {
		if _, err := layers.Parse([]byte(good), layers.Extra(key)); !errors.Is(err, layers.ErrOption) {
			t.Errorf("Extra(%q): %v, want ErrOption", key, err)
		}
	}
}

// TestAProgramKeyTheTableReadsIsRefused: programs.<name> of a key Parse reads itself is ErrOption.
func TestAProgramKeyTheTableReadsIsRefused(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"programs.program", "programs.file"} {
		if _, err := layers.Parse([]byte(good), layers.Extra(key)); !errors.Is(err, layers.ErrOption) {
			t.Errorf("Extra(%q): %v, want ErrOption", key, err)
		}
	}
}

// TestAnAlsoTakesNoExtraKey: external.<name> is a key of the library's row, not of an also inside it.
func TestAnAlsoTakesNoExtraKey(t *testing.T) {
	t.Parallel()
	data := strings.Replace(good, "        until: SHOP-12\n", "        until: SHOP-12\n        tier: gold\n", 1)
	_, err := layers.Parse([]byte(data), layers.Extra("external.tier"))
	if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), "tier is not a key of an also") {
		t.Fatalf("Parse = %v, want ErrTable naming tier", err)
	}
}

// TestProgramsWithNoExtraKeyCompareEqual: two rows with no extra key, from two parses, are equal by ==,
// whether or not a key was named.
func TestProgramsWithNoExtraKeyCompareEqual(t *testing.T) {
	t.Parallel()
	a := parse(t, good)
	b := parse(t, good, layers.Extra("programs.sandbox"))
	for i := range a.Programs {
		if a.Programs[i] != b.Programs[i] {
			t.Errorf("%+v != %+v", a.Programs[i], b.Programs[i])
		}
	}
}

// TestPendingPackagesAreKnownButInNoRow: a package Pending names counts where a may, an owner, an also or a
// within names it, and keeps its row from being empty, yet no row holds it and no program may name it as an
// adapter; a pending package of no row, one a row lists, and one named twice, are refused.
func TestPendingPackagesAreKnownButInNoRow(t *testing.T) {
	data := strings.Replace(good, "may: [internal/app, internal/store, internal/clock]", "may: [internal/app, internal/store, internal/clock, internal/mail]", 1)
	data = strings.Replace(data, "    packages: [internal/archtest]\n", "", 1)
	data = strings.Replace(data, "    why: weighed and not taken\n", "    owner: internal/mail\n", 1)
	if _, err := layers.Parse([]byte(data)); err == nil {
		t.Fatal("a table naming packages no row holds is read with nothing pending")
	}
	tab := parse(t, data, layers.Pending("legacy", "internal/mail"), layers.Pending("checks", "internal/archtest"))
	if tab.RowOf("internal/mail") != nil || !slices.Equal(tab.Pending("legacy"), []string{"internal/mail"}) {
		t.Errorf("RowOf(internal/mail) = %v, Pending(legacy) = %v", tab.RowOf("internal/mail"), tab.Pending("legacy"))
	}
	adapter := strings.Replace(data, "adapter: internal/store", "adapter: internal/mail", 1)
	for _, tc := range []struct {
		name string
		data string
		opts []layers.Option
		want string
	}{
		{"a layer that is no row", data, []layers.Option{layers.Pending("legacy", "internal/mail"), layers.Pending("gone", "internal/archtest")}, "pending: layer gone is no row"},
		{"a listed package", data, []layers.Option{layers.Pending("legacy", "internal/mail", "internal/store"), layers.Pending("checks", "internal/archtest")}, "internal/store is pending and is in layer legacy already"},
		{"named twice", data, []layers.Option{layers.Pending("legacy", "internal/mail"), layers.Pending("checks", "internal/archtest", "internal/mail")}, "internal/mail is pending twice, for layers legacy and checks"},
		{"an adapter", adapter, []layers.Option{layers.Pending("legacy", "internal/mail"), layers.Pending("checks", "internal/archtest")}, "its adapter internal/mail is not a package of a host layer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := layers.Parse([]byte(tc.data), tc.opts...)
			if !errors.Is(err, layers.ErrTable) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse = %v, want ErrTable naming %q", err, tc.want)
			}
		})
	}
}

// FuzzParse: any bytes are read or refused with ErrTable, never a panic.
func FuzzParse(f *testing.F) {
	f.Add([]byte(good))
	f.Add([]byte("module: m\nlayers:\n  - {layer: a, kind: pure, std: [], holds: h, why: w, patterns: [a/...]}\n"))
	f.Add([]byte("a: &x [*x]\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		tab, err := layers.Parse(data, layers.Extra("galaxy", "layers.colour"))
		if err != nil {
			if !errors.Is(err, layers.ErrTable) {
				t.Fatalf("Parse = %v, not ErrTable", err)
			}
			return
		}
		for _, r := range tab.Rows {
			for _, p := range r.Packages {
				if tab.RowOf(p) == nil || !tab.May(p, p, false) {
					t.Fatalf("a listed package %s is in no row", p)
				}
			}
		}
	})
}
