package layers_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/birdtable/hatch/layers"
)

// blocks is a lint file holding both pairs of markers, with text around them that is not the table's.
const blocks = "linters:\n  settings:\n    depguard:\n      rules:\n        keep-me:\n          files: [\"$all\"]\n" +
	"        " + layers.BeginMark + "\n        old row\n        " + layers.EndMark + "\n" +
	"  exclusions:\n    rules:\n      " + layers.ProgramsBeginMark + "\n      old exclusion\n      " + layers.ProgramsEndMark + "\n" +
	"      - path: kept\n"

func lint(t *testing.T, tab *layers.Table, current string, extra ...string) string {
	t.Helper()
	out, err := tab.Lint([]byte(current), extra...)
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	return string(out)
}

// rule is the text of the depguard rule named name in a rendered lint file, up to the next rule.
func rule(t *testing.T, lintFile, name string) string {
	t.Helper()
	at := strings.Index(lintFile, "\n        "+name+":\n")
	if at < 0 {
		t.Fatalf("no rule %s in:\n%s", name, lintFile)
	}
	rest := lintFile[at+1:]
	next := regexp.MustCompile(`\n        [a-z#>-]`).FindStringIndex(rest[1:])
	if next == nil {
		return rest
	}
	return rest[:next[0]+1]
}

// TestARowCoversItsFolderButTheSubfoldersWithRowsOfTheirOwn: behaviour 5. A row's rule holds its whole
// folder, less each folder below it that another row lists or carves, and internal holds its own files only.
func TestARowCoversItsFolderButTheSubfoldersWithRowsOfTheirOwn(t *testing.T) {
	tab := parse(t, `module: example.com/m
layers:
  - layer: top
    kind: host
    packages: [internal, internal/app]
    holds: the top
    why: top
  - layer: sub
    kind: host
    packages: [internal/app/sub]
    holds: below
    why: sub
`)
	out := lint(t, tab, blocks)
	for name, files := range map[string]string{
		"layer-internal": `files: ["**/internal/*.go"]`,
		"layer-app":      `files: ["**/internal/app/**", "!**/internal/app/sub/**"]`,
		"layer-app-sub":  `files: ["**/internal/app/sub/**"]`,
	} {
		if r := rule(t, out, name); !strings.Contains(r, files) {
			t.Errorf("rule %s does not hold %s:\n%s", name, files, r)
		}
	}
	// The carve of good's domain pattern is left out of its rule as a listing row's subfolder is.
	if r := rule(t, lint(t, parse(t, good), blocks), "layer-domain"); !strings.Contains(r, `"!**/internal/domain/legacy/**"`) {
		t.Errorf("the domain rule holds its carve:\n%s", r)
	}
}

// TestTheLintBlocksAreWrittenOnlyBetweenTheirMarkers: behaviour 7.
func TestTheLintBlocksAreWrittenOnlyBetweenTheirMarkers(t *testing.T) {
	tab := parse(t, good)
	out := lint(t, tab, blocks, "        extra-row:\n          files: [\"$all\"]\n")
	t.Run("the text outside the markers is kept and the old rows are gone", func(t *testing.T) {
		for _, keep := range []string{"keep-me:", "- path: kept", "extra-row:"} {
			if !strings.Contains(out, keep) {
				t.Errorf("lost %q", keep)
			}
		}
		for _, gone := range []string{"old row", "old exclusion"} {
			if strings.Contains(out, gone) {
				t.Errorf("kept %q", gone)
			}
		}
	})
	t.Run("the same bytes twice", func(t *testing.T) {
		if again := lint(t, tab, out, "        extra-row:\n          files: [\"$all\"]\n"); again != out {
			t.Errorf("a second render differs:\n%s\nfrom:\n%s", again, out)
		}
	})
	t.Run("a file without the markers, or with one of a pair, is refused", func(t *testing.T) {
		for name, current := range map[string]string{
			"no markers":                    "linters: {}\n",
			"no end of the layer block":     strings.Replace(blocks, layers.EndMark, "", 1),
			"no end of the program block":   strings.Replace(blocks, layers.ProgramsEndMark, "", 1),
			"no begin of the program block": strings.Replace(blocks, layers.ProgramsBeginMark, "", 1),
		} {
			if _, err := tab.Lint([]byte(current)); !errors.Is(err, layers.ErrNoBlock) {
				t.Errorf("%s: err %v, want ErrNoBlock", name, err)
			}
		}
	})
	t.Run("the program block spares each adapter's non-test files alone", func(t *testing.T) {
		for _, adapter := range []string{"internal/store", "internal/clock"} {
			if !strings.Contains(out, "'"+layers.NonTestFiles(adapter)+"'") {
				t.Errorf("no exclusion for %s", adapter)
			}
		}
		if strings.Contains(out, layers.NonTestFiles("internal/app")) {
			t.Error("internal/app starts no program but is spared")
		}
	})
}

// TestNonTestFilesIsAnchored: behaviour 7. The path matches the package's own non-test files: no
// subfolder, no sibling whose name it prefixes, no folder it ends, and no test file.
func TestNonTestFilesIsAnchored(t *testing.T) {
	re := regexp.MustCompile(layers.NonTestFiles("internal/store"))
	for path, want := range map[string]bool{
		"internal/store/store.go":      true,
		"internal/store/a.go":          true,
		"internal/store/test.go":       true,
		"internal/store/store_test.go": false,
		"internal/store/sub/x.go":      false,
		"internal/storex/x.go":         false,
		"other/internal/store/x.go":    false,
		"internal/store/x.go.bak":      false,
	} {
		if got := re.MatchString(path); got != want {
			t.Errorf("%s: match %v, want %v", path, got, want)
		}
	}
}

// TestTheDocNamesEveryRowLibraryAndProgram: behaviour 10, for the keys hatch reads.
func TestTheDocNamesEveryRowLibraryAndProgram(t *testing.T) {
	tab := parse(t, good)
	doc := tab.Doc()
	if !strings.HasPrefix(doc, layers.DocHeader+"\n") {
		t.Errorf("the doc does not open with its header:\n%s", doc)
	}
	for _, r := range tab.Rows {
		if !strings.Contains(doc, "| "+r.Layer+" | "+string(r.Kind)+" |") || !strings.Contains(doc, "- **"+r.Layer+".** "+r.Why) {
			t.Errorf("the doc misses row %s", r.Layer)
		}
	}
	for _, want := range []string{
		"| `example.com/db` | `internal/store`, and `internal/clock` until SHOP-12, and `internal/archtest` in its tests (the repository's test opens a database) |",
		"| `example.com/db/driver` | `internal/clock`, and every package below `internal/domain` |",
		"it replaces `example.com/olddecimal`",
		"| `example.com/unused` | nothing: weighed and not taken |",
		"| `git` | `internal/store` |",
		"| `ssh-keygen` | `internal/clock/keys.go` |",
		"Its standard packages, and no other: `errors`, `fmt`, `strings`.",
		"A pure package's non-test files refuse these calls too: `time.Now`.",
		"`hatch layers --check`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("the doc misses %q", want)
		}
	}
	if doc != tab.Doc() {
		t.Error("a second Doc differs")
	}
}

// TestADocMarksPendingPackagesAndOmitsWhatTheTableLacks: behaviour 10. A pending package shows in its
// row as the Pending option gives it; a table with no effects, libraries or programs writes none of those sections.
func TestADocMarksPendingPackagesAndOmitsWhatTheTableLacks(t *testing.T) {
	doc := parse(t, `module: example.com/m
layers:
  - layer: core
    kind: pure
    packages: [internal/core]
    std: []
    holds: the core
    why: the core stands alone
`, layers.Pending("core", "internal/core/next")).Doc()
	if !strings.Contains(doc, "| core | pure | `internal/core`; pending: `internal/core/next` | the core | nothing |") {
		t.Errorf("no pending mark:\n%s", doc)
	}
	for _, absent := range []string{"## What only an edge", "## Each library", "## The outside programs"} {
		if strings.Contains(doc, absent) {
			t.Errorf("the doc writes %q for a table without it", absent)
		}
	}
}

// TestAReplacedLibraryIsBannedEverywhereNamingItsReplacement: behaviour 12.
func TestAReplacedLibraryIsBannedEverywhereNamingItsReplacement(t *testing.T) {
	r := rule(t, lint(t, parse(t, good), blocks), "ban-olddecimal")
	for _, want := range []string{`files: ["$all"]`, "pkg: example.com/olddecimal", `"example.com/olddecimal is replaced; import example.com/decimal instead"`} {
		if !strings.Contains(r, want) {
			t.Errorf("the ban misses %q:\n%s", want, r)
		}
	}
}

const base = `version: "2"
linters:
  settings:
    depguard:
      rules:
        # slot layer-rows begin
        base-default-row: {}
        # slot layer-rows end
        shared: {}
    forbidigo:
      forbid:
        # slot forbid begin
        - pattern: base-default
        # slot forbid end
  exclusions:
    rules:
      # slot exclusions-generated begin
      # slot exclusions-generated end
      - path: base-kept
`

// TestJoinPutsTheProjectInItsSlotsAndTheTableInItsOwn: behaviour 14, without the preset equality, which
// is the caller's.
func TestJoinPutsTheProjectInItsSlotsAndTheTableInItsOwn(t *testing.T) {
	tab := parse(t, good)
	out, err := tab.Join([]byte(base), []byte("forbid: |\n  - pattern: mine\n    files: [{{programs}}]\n"))
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	s := string(out)
	for _, want := range []string{
		"        - pattern: mine\n          files: [\"!**/internal/store/**\", \"!**/internal/clock/keys.go\"]\n",
		"        base-default-row: {}\n        " + layers.BeginMark + "\n",
		"        shared: {}\n",
		"      - path: base-kept\n",
		"layer-app:",
		"'" + layers.NonTestFiles("internal/store") + "'",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the joined file misses %q:\n%s", want, s)
		}
	}
	for _, gone := range []string{"# slot", "base-default\n"} {
		if strings.Contains(s, gone) {
			t.Errorf("the joined file keeps %q", gone)
		}
	}
	again, err := tab.Join([]byte(base), []byte("forbid: |\n  - pattern: mine\n    files: [{{programs}}]\n"))
	if err != nil || string(again) != s {
		t.Errorf("a second Join differs (%v)", err)
	}
	t.Run("a project that names no slot keeps every default", func(t *testing.T) {
		out, err := tab.Join([]byte(base), nil)
		if err != nil || !strings.Contains(string(out), "- pattern: base-default\n") {
			t.Errorf("err %v:\n%s", err, out)
		}
	})
	t.Run("a table with no programs leaves the exclusions slot empty", func(t *testing.T) {
		out, err := parse(t, "module: example.com/m\nlayers:\n  - layer: a\n    kind: host\n    packages: [a]\n    holds: a\n    why: a\n").Join([]byte(base), nil)
		if err != nil || strings.Contains(string(out), layers.ProgramsBeginMark) {
			t.Errorf("err %v:\n%s", err, out)
		}
	})
}

// TestABaseAndProjectThatDoNotFitAreRefusedNamingTheSlot: behaviour 14.
func TestABaseAndProjectThatDoNotFitAreRefusedNamingTheSlot(t *testing.T) {
	tab := parse(t, good)
	for name, c := range map[string]struct{ base, project, slot string }{
		"a slot never ended":              {strings.Replace(base, "# slot forbid end\n", "", 1), "", "forbid"},
		"a slot begun twice":              {base + "# slot forbid begin\n# slot forbid end\n", "", "forbid"},
		"an end with no begin":            {base + "# slot stray end\n", "", "line"},
		"the layer rows slot missing":     {strings.Replace(strings.Replace(base, "# slot layer-rows begin\n", "", 1), "# slot layer-rows end\n", "", 1), "", "layer-rows"},
		"text for a slot the base lacks":  {base, "nowhere: x\n", "nowhere"},
		"text for the table's exclusions": {base, "exclusions-generated: x\n", "exclusions-generated"},
		"a slot named twice":              {base, "forbid: a\nforbid: b\n", "forbid"},
		"a slot given a list":             {base, "forbid: [a]\n", "forbid"},
		"a project that is a list":        {base, "- forbid\n", "mapping"},
	} {
		_, err := tab.Join([]byte(c.base), []byte(c.project))
		if !errors.Is(err, layers.ErrSlots) || !strings.Contains(err.Error(), c.slot) {
			t.Errorf("%s: err %v, want ErrSlots naming %s", name, err, c.slot)
		}
	}
}

// TestProgramGlobsNameTheAdapterOrItsOneFile: behaviour 15.
func TestProgramGlobsNameTheAdapterOrItsOneFile(t *testing.T) {
	if got, want := parse(t, good).ProgramGlobs(), `"!**/internal/store/**", "!**/internal/clock/keys.go"`; got != want {
		t.Errorf("ProgramGlobs %s, want %s", got, want)
	}
	for _, file := range []string{"keys", "keys_test.go", "sub/keys.go", "*.go", "Keys.go"} {
		data := strings.Replace(good, "file: keys.go", "file: "+file, 1)
		if _, err := layers.Parse([]byte(data)); !errors.Is(err, layers.ErrTable) {
			t.Errorf("file %q: err %v, want ErrTable", file, err)
		}
	}
}
