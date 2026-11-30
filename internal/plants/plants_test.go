package plants

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain lets this test binary stand in for the linter: asked to lint the whole module ("./..."), it exits
// with $PLANTS_SYSTEM_CODE; asked to lint the planted folders, it prints the file $PLANTS_ISSUES holds and
// exits with $PLANTS_LINT_CODE.
func TestMain(m *testing.M) {
	if os.Getenv("PLANTS_STAND_IN") != "" {
		for _, a := range os.Args[1:] {
			if a == "./..." {
				if os.Getenv("PLANTS_SYSTEM_CODE") == "1" {
					os.Exit(1)
				}
				os.Exit(0)
			}
		}
		b, _ := os.ReadFile(os.Getenv("PLANTS_ISSUES"))
		os.Stdout.Write(b)
		if os.Getenv("PLANTS_LINT_CODE") == "3" {
			os.Exit(3)
		}
		if len(b) > 0 {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const table = `module: example.com/lib
layers:
  - layer: a
    kind: pure
    packages: [a]
    std: []
    holds: the first
    why: a imports nothing
  - layer: b
    kind: pure
    packages: [b]
    may: [a]
    std: []
    holds: the second
    why: b imports a alone
`

const lintFile = `linters:
  settings:
    depguard:
      rules:
        layers-a:
          files: ["$all", "!**/*_test.go"]
        layers-a-tests:
          files: ["$test"]
        layers-b:
          files: ["$all", "!**/*_test.go"]
        layers-b-tests:
          files: ["$test"]
        layers-no-row:
          files: ["$all", "!**/a/*.go", "!**/b/*.go"]
`

const issueText = `plants/a/p.go:3:8: import 'os' is not allowed from list 'layers-a': no (depguard)
plants/b/p.go:3:8: import 'net' is not allowed from list 'layers-b': no (depguard)
plants/norow/p.go:3:8: import 'fmt' is not allowed from list 'layers-no-row': no (depguard)
`

// fixture is a module in a folder of its own, where a green proof of two rows is: change a file of it, then
// run.
type fixture struct{ t *testing.T }

func newFixture(t *testing.T) fixture {
	t.Helper()
	t.Chdir(t.TempDir())
	f := fixture{t}
	f.write("layers.yaml", table)
	f.write(".golangci.yml", lintFile)
	f.write("a/a.go", "package a\n")
	f.write("b/b.go", "package b\n")
	f.write("plants/a/p.go", "package p\n\nimport _ \"os\" // want layers-a\n")
	f.write("plants/b/p.go", "package p\n\nimport _ \"net\" // want layers-b\n")
	f.write("plants/norow/p.go", "package p\n\nimport _ \"fmt\" // want layers-no-row\n")
	f.write("issues.txt", issueText)
	t.Setenv("PLANTS_STAND_IN", "1")
	t.Setenv("PLANTS_ISSUES", filepath.Join(".", "issues.txt"))
	return f
}

func (f fixture) write(name, body string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) run(extra ...string) (int, string, string) {
	f.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	args := append([]string{"--table", "layers.yaml", "--lint", ".golangci.yml", "--plants", "plants", "--golangci-lint", exe}, extra...)
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func (f fixture) wantRed(code int, out, errb, in string) {
	f.t.Helper()
	if code != 1 || !strings.Contains(errb, in) {
		f.t.Errorf("exit %d, out %q, err %q, want 1 and stderr naming %q", code, out, errb, in)
	}
}

// Every want line met by its issue, rows, rules and plants the same folders, is green.
//
// What it costs when this fails: a gate that is green for the wrong reason is read as proof, or a proof is red
// for a module that holds.
func TestEveryWantMetByItsIssueIsGreen(t *testing.T) {
	f := newFixture(t)
	code, out, errb := f.run()
	if code != 0 || !strings.Contains(out, "3 planted imports red, each by its rule") {
		t.Errorf("exit %d, out %q, err %q, want 0 and the three planted imports", code, out, errb)
	}
}

// A loosened row leaves its plant unreported: a want line with no issue is red.
//
// What it costs when this fails: a row that forbids nothing passes, and the layer it names is open.
func TestAWantLineWithNoIssueIsRed(t *testing.T) {
	f := newFixture(t)
	f.write("issues.txt", strings.Replace(issueText, "plants/b/p.go:3:8: import 'net' is not allowed from list 'layers-b': no (depguard)\n", "", 1))
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "depguard on the planted packages is not their want lines")
	if !strings.Contains(errb, "plants/b/p.go:3 layers-b") {
		t.Errorf("stderr %q does not name the want line with no issue", errb)
	}
}

// An issue with no want line is red, and so is one by a rule other than the want line's.
//
// What it costs when this fails: a plant refused for the wrong reason is read as proof of its row.
func TestAnIssueWithNoWantLineOrByAnotherRuleIsRed(t *testing.T) {
	f := newFixture(t)
	f.write("issues.txt", issueText+"plants/a/p.go:9:8: import 'io' is not allowed from list 'layers-a': no (depguard)\n")
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "plants/a/p.go:9 layers-a")
	f.write("issues.txt", strings.Replace(issueText, "from list 'layers-b'", "from list 'layers-a'", 1))
	code, out, errb = f.run()
	f.wantRed(code, out, errb, "plants/b/p.go:3 layers-a")
}

// A folder with no want line proves nothing, and is red.
//
// What it costs when this fails: an empty plant folder passes every row.
func TestNoWantLineAtAllIsRed(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"a", "b", "norow"} {
		f.write("plants/"+p+"/p.go", "package p\n")
	}
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "no want line under plants, so nothing is proved red")
}

// A row that names a folder with no Go files is red.
//
// What it costs when this fails: a row for a package that was moved is read as held.
func TestARowNamingAFolderWithNoGoFilesIsRed(t *testing.T) {
	f := newFixture(t)
	f.write("b/b.go", "")
	if err := os.Remove("b/b.go"); err != nil {
		t.Fatal(err)
	}
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "the row b of layers.yaml names no folder of Go files")
}

// The rows, the layers-<path> rules, the layers-<path>-tests rules, layers-no-row's folders and the planted
// folders are one set of folders: each that differs is red.
//
// What it costs when this fails: a row added with no rule, or a rule with no row, is never proved.
func TestRowsRulesAndPlantsMustNameTheSameFolders(t *testing.T) {
	cases := []struct {
		name string
		edit func(f fixture)
		want string
	}{
		{"a code rule missing", func(f fixture) {
			f.write(".golangci.yml", strings.Replace(lintFile, "        layers-b:\n          files: [\"$all\", \"!**/*_test.go\"]\n", "", 1))
		}, "the layers-<path> rules are not the rows"},
		{"a tests rule missing", func(f fixture) {
			f.write(".golangci.yml", strings.Replace(lintFile, "        layers-b-tests:\n          files: [\"$test\"]\n", "", 1))
		}, "the layers-<path>-tests rules are not the rows"},
		{"a folder layers-no-row keeps", func(f fixture) {
			f.write(".golangci.yml", strings.Replace(lintFile, ", \"!**/b/*.go\"", "", 1))
		}, "the folders layers-no-row leaves out are not the rows"},
		{"a plant folder missing", func(f fixture) {
			if err := os.Remove("plants/b/p.go"); err != nil {
				t.Fatal(err)
			}
		}, "the planted folders under plants are not the rows"},
		{"a row with no rule", func(f fixture) {
			f.write("layers.yaml", table+"  - layer: c\n    kind: pure\n    packages: [c]\n    std: []\n    holds: the third\n    why: c imports nothing\n")
			f.write("c/c.go", "package c\n")
		}, "the layers-<path> rules are not the rows"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.edit(f)
			code, out, errb := f.run()
			f.wantRed(code, out, errb, c.want)
		})
	}
}

// A table that does not read, and a lint file that does not read, are red, not green.
//
// What it costs when this fails: a typo in the table is read as no rows to prove.
func TestATableOrLintFileThatDoesNotReadIsRed(t *testing.T) {
	f := newFixture(t)
	f.write("layers.yaml", "module: x\nlayers: nope\n")
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "layers.yaml")
	f = newFixture(t)
	f.write(".golangci.yml", "linters: [\n")
	code, out, errb = f.run()
	f.wantRed(code, out, errb, ".golangci.yml")
}

// A linter that does not run to a verdict (an exit other than 0 and 1) proves nothing, and is red.
//
// What it costs when this fails: a linter that cannot load its config gives no issues, which is read as a
// plant that was not refused, or, with no want line, as a green.
func TestALinterThatFailsToRunIsRed(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PLANTS_LINT_CODE", "3")
	code, out, errb := f.run()
	f.wantRed(code, out, errb, "the linter exited 3, so nothing is proved")
}

// Each --system runs the linter over the module: a red one is exit 1, and the others still print.
//
// What it costs when this fails: a layer breach that only one system builds is never seen.
func TestEachSystemIsLintedAndARedOneIsRed(t *testing.T) {
	f := newFixture(t)
	code, out, errb := f.run("--system", "linux", "--system", "windows/amd64")
	if code != 0 || !strings.Contains(out, ": linux: ok\n") || !strings.Contains(out, ": windows/amd64: ok\n") {
		t.Fatalf("exit %d, out %q, err %q, want 0 and a line for each system", code, out, errb)
	}
	t.Setenv("PLANTS_SYSTEM_CODE", "1")
	code, out, errb = f.run("--system", "linux", "--system", "windows")
	if code != 1 || !strings.Contains(out, ": windows: red") || !strings.Contains(out, ": linux: red") {
		t.Errorf("exit %d, out %q, err %q, want 1 and both systems red", code, out, errb)
	}
}

// A red proof runs no system.
//
// What it costs when this fails: the whole module is linted on every system to report a proof already red.
func TestARedProofRunsNoSystem(t *testing.T) {
	f := newFixture(t)
	f.write("issues.txt", "")
	code, out, errb := f.run("--system", "linux")
	f.wantRed(code, out, errb, "depguard on the planted packages")
	if strings.Contains(out, "linux") {
		t.Errorf("out %q: a system ran after a red proof", out)
	}
}

// A missing flag, a linter that is not a file, a plants folder that is not a clean relative path, a system in
// a form it is not or twice, and a stray argument are exit 2, and nothing runs.
//
// What it costs when this fails: a mistyped row is a green gate that proved nothing.
func TestAWrongFlagIsAUsageError(t *testing.T) {
	f := newFixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := []string{"--table", "layers.yaml", "--lint", ".golangci.yml", "--plants", "plants", "--golangci-lint", exe}
	with := func(drop string, add ...string) []string {
		var out []string
		for i := 0; i < len(base); i += 2 {
			if base[i] != drop {
				out = append(out, base[i], base[i+1])
			}
		}
		return append(out, add...)
	}
	for name, args := range map[string][]string{
		"no table":           with("--table"),
		"no lint":            with("--lint"),
		"no plants":          with("--plants"),
		"no linter":          with("--golangci-lint"),
		"linter not a file":  with("--golangci-lint", "--golangci-lint", "no-such-linter"),
		"linter is a folder": with("--golangci-lint", "--golangci-lint", "."),
		"plants up a level":  with("--plants", "--plants", "../plants"),
		"plants is the top":  with("--plants", "--plants", "."),
		"a system malformed": with("", "--system", "Linux"),
		"a system twice":     with("", "--system", "linux", "--system", "linux"),
		"a stray argument":   with("", "extra"),
	} {
		var out, errb bytes.Buffer
		code := Run(context.Background(), args, &out, &errb)
		if code != 2 || out.Len() != 0 || errb.Len() == 0 {
			t.Errorf("%s: exit %d, out %q, err %q, want 2 and a message", name, code, out.String(), errb.String())
		}
	}
	_ = f
}
