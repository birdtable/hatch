package plants

import (
	"strings"
	"testing"

	"github.com/birdtable/hatch/layers"
)

// consoleTable is go-console's shape: the row of ui, which may import uitest-free packages of the module, beside
// shell and measure, which take the standard library and one library.
func consoleTable() *layers.Table {
	return &layers.Table{
		Module: "example.com/console",
		Rows: []layers.Row{
			{Layer: "look", Packages: []string{"ui"}, May: []string{"shell", "measure"}},
			{Layer: "quoter", Packages: []string{"shell"}, May: []string{}},
			{Layer: "pure", Kind: layers.KindPure, Packages: []string{"calc"}, May: []string{"measure"}, Std: []string{"fmt", "os"}},
		},
	}
}

// consoleLint is go-console's real rules, as far as the layers are held: strict, by files, the allow list of ui
// naming the module's packages beside its libraries.
const consoleLint = `linters:
  settings:
    depguard:
      rules:
        ui-imports:
          files: ["**/ui/**", "!$test"]
          list-mode: strict
          allow:
            - $gostd
            - charm.land
            - github.com/spf13/cobra
            - example.com/console/measure
            - example.com/console/shell
            - example.com/console/ui
            - example.com/run/exit
        shell-imports:
          files: ["**/shell/**", "!$test"]
          list-mode: strict
          allow:
            - $gostd
        calc-imports:
          files: ["**/calc/**", "!$test"]
          list-mode: strict
          allow:
            - fmt
            - os
            - example.com/console/measure
`

func driftOf(t *testing.T, tab *layers.Table, lint string) []string {
	t.Helper()
	gs, err := guards([]byte(lint))
	if err != nil {
		t.Fatal(err)
	}
	return drift(tab, gs)
}

func wantDrift(t *testing.T, got []string, in ...string) {
	t.Helper()
	all := strings.Join(got, "\n")
	if len(got) != len(in) {
		t.Errorf("drift:\n%s\nwant %d lines, got %d", all, len(in), len(got))
	}
	for _, w := range in {
		if !strings.Contains(all, w) {
			t.Errorf("drift:\n%s\nwant a line naming %q", all, w)
		}
	}
}

// A table and a lint file that agree, in go-console's shape, say nothing: the row's own package, the libraries and
// $gostd in an allow list are not read, and a package with its std named is held to it.
//
// What it costs when this fails: a library that holds is refused, or the check is green because it reads nothing.
func TestRowsAndRulesThatAgreeDriftNowhere(t *testing.T) {
	wantDrift(t, driftOf(t, consoleTable(), consoleLint))
}

// A package a row may import that its rule does not allow is named, with the layer and the rule.
//
// What it costs when this fails: a row says a package may be imported and the linter refuses it, or the
// reverse, and nobody reviewed the list the linter holds.
func TestAMayThatTheRuleLacksIsNamed(t *testing.T) {
	lint := strings.Replace(consoleLint, "            - example.com/console/measure\n            - example.com/console/shell\n", "            - example.com/console/shell\n", 1)
	wantDrift(t, driftOf(t, consoleTable(), lint),
		"the layer look lists the package example.com/console/measure in its row and the allow list of the depguard rule ui-imports does not")
}

// A package the rule allows that no row's may lists is named, with the rule and the layer.
//
// What it costs when this fails: the linter lets the layer import what its row never listed.
func TestAnAllowThatTheMayLacksIsNamed(t *testing.T) {
	lint := strings.Replace(consoleLint, "            - example.com/run/exit\n", "            - example.com/run/exit\n            - example.com/console/extra\n", 1)
	wantDrift(t, driftOf(t, consoleTable(), lint),
		"the allow list of the depguard rule ui-imports allows the package example.com/console/extra and the row of the layer look does not list it")
}

// The same pair for std: a standard package the row lists that the rule lacks, and one the rule names that the
// row lacks, each named; a rule that allows $gostd is not read for std.
//
// What it costs when this fails: a pure layer takes a standard package its row never listed.
func TestAStdOnOneSideIsNamed(t *testing.T) {
	lint := strings.Replace(consoleLint, "            - os\n", "            - io\n", 1)
	wantDrift(t, driftOf(t, consoleTable(), lint),
		"the layer pure lists the standard package os in its row and the allow list of the depguard rule calc-imports does not",
		"the allow list of the depguard rule calc-imports allows the standard package io and the row of the layer pure does not list it")
}

// A rule that holds the tests too, or is named layers-<path>-tests, is the row's tests rule: it is compared with
// the same may, and the row's own package and the table's test packages beside it are not read.
//
// What it costs when this fails: the tests of a layer import what its row does not say, and nothing names it.
func TestATestsRuleIsPairedByItsFilesOrItsName(t *testing.T) {
	const lint = `linters:
  settings:
    depguard:
      rules:
        ui-all:
          files: ["**/ui/**"]
          list-mode: strict
          allow:
            - $gostd
            - example.com/console/shell
            - example.com/console/measure
            - example.com/console/ui
            - example.com/console/uitest
        layers-shell-tests:
          files: ["**/shell/*_test.go"]
          list-mode: strict
          allow:
            - $gostd
            - example.com/console/shell
            - example.com/console/measure
`
	tab := consoleTable()
	tab.Rows = append(tab.Rows, layers.Row{Layer: "driver", Kind: layers.KindTests, Packages: []string{"uitest"}})
	wantDrift(t, driftOf(t, tab, lint),
		"the allow list of the depguard rule layers-shell-tests allows the package example.com/console/measure and the row of the layer quoter does not list it")
}

// A row with no rule, a rule with no row, a rule that is not strict and a row whose package is the module's
// root say nothing, as before.
//
// What it costs when this fails: a table that names more or less than its lint file is refused for a reason
// this check does not own.
func TestWhatIsNotPairedSaysNothing(t *testing.T) {
	const lint = `linters:
  settings:
    depguard:
      rules:
        ui-imports:
          files: ["**/ui/**", "!$test"]
          allow: [example.com/console/anything]
        stray-imports:
          files: ["**/stray/**", "!$test"]
          list-mode: strict
          allow: [example.com/console/anything]
`
	tab := consoleTable()
	tab.Rows = append(tab.Rows, layers.Row{Layer: "root", Packages: []string{"."}, May: []string{"measure"}})
	wantDrift(t, driftOf(t, tab, lint))
}

// A pattern in a row's may stands for the folder, which an allow of the folder covers with what is below it.
//
// What it costs when this fails: a row that lists a folder of packages is called drifted from a rule that allows it.
func TestAPatternInMayIsTheFolder(t *testing.T) {
	tab := &layers.Table{Module: "example.com/console", Rows: []layers.Row{{Layer: "look", Packages: []string{"ui"}, May: []string{"parts/..."}}}}
	const lint = `linters:
  settings:
    depguard:
      rules:
        ui-imports:
          files: ["**/ui/**", "!$test"]
          list-mode: strict
          allow: [example.com/console/parts]
`
	wantDrift(t, driftOf(t, tab, lint))
}

// The proof is red at the first drift, with the layer and the import named, before the linter runs.
//
// What it costs when this fails: a library's proof is green while its rows and its rules disagree.
func TestAProofWithDriftIsRedAndNamesIt(t *testing.T) {
	f := newFixture(t)
	f.write(".golangci.yml", lintFile+`        a-imports:
          files: ["**/a/**", "!$test"]
          list-mode: strict
          allow: [example.com/lib/b]
`)
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "the allow list of the depguard rule a-imports allows the package example.com/lib/b and the row of the layer a does not list it")
}

// A pure row whose paired code rule allows $gostd is named: the rule holds the layer to every standard package,
// more than the row's std, which a pure row lists each exactly.
//
// What it costs when this fails: the lint loosens a pure layer past its reviewed row and the proof stays green.
func TestAPureRowWhoseRuleAllowsGostdIsNamed(t *testing.T) {
	lint := strings.Replace(consoleLint, "            - fmt\n            - os\n", "            - $gostd\n", 1)
	wantDrift(t, driftOf(t, consoleTable(), lint),
		"the layer pure is a pure row and the depguard rule calc-imports allows $gostd, which allows every standard package, not the row's std")
}

// A table whose rules are not named layers-<path> but are paired with the rows by their files, as go-console's
// ui-imports is, is the same set of folders as its rows: the proof holds it, and names a rule by the name it has.
//
// What it costs when this fails: a library that holds its layers by files, with rules it named itself, is refused
// by the name check before the drift check is reached.
func TestRulesPairedByFilesAreTheRowsFolders(t *testing.T) {
	f := newFixture(t)
	f.write(".golangci.yml", strings.Replace(strings.Replace(lintFile,
		"        layers-b:\n          files: [\"$all\", \"!**/*_test.go\"]\n",
		"        b-imports:\n          files: [\"**/b/**\", \"!$test\"]\n          list-mode: strict\n          allow: [example.com/lib/a]\n", 1),
		"        layers-b-tests:\n          files: [\"$test\"]\n",
		"        b-all:\n          files: [\"**/b/**\"]\n          list-mode: strict\n          allow: [example.com/lib/a]\n", 1))
	f.write("plants/b/p.go", "package p\n\nimport _ \"net\" // want b-imports\n")
	f.write("issues.txt", strings.Replace(issueText, "list 'layers-b'", "list 'b-imports'", 1))
	code, out, errb := f.run()
	if code != 0 || !strings.Contains(out, "3 planted imports red, each by its rule") {
		t.Errorf("exit %d, out %q, err %q, want 0 and the three planted imports", code, out, errb)
	}
	// and a row whose files-paired rule is gone is still named.
	f.write(".golangci.yml", strings.Replace(lintFile, "        layers-b:\n          files: [\"$all\", \"!**/*_test.go\"]\n", "", 1))
	code, out, errb = f.run()
	f.wantRed(code, out, errb, "the layers-<path> rules are not the rows")
}
