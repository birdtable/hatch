// Package plants proves a module's layer rows are red: planted packages that each import what their row
// forbids, and the issues the linter gives them held to the lines that say what it must give.
//
// Built on: the public layers package, which reads the table, go-proc's proc.Run, which runs the linter, and
// internal/each, which lints the whole module for each system.
// Adds: the want lines of the planted folder, the rules of the lint file, and the comparison of the table's
// rows, the lint rules, the plant folders and the issues.
// Configured by: the caller. The table, the lint file, the planted folder and the linter are flags; hatch holds
// no row, no rule and no import of its own.
package plants

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/birdtable/go-proc/proc"
	"go.yaml.in/yaml/v3"

	"github.com/birdtable/hatch/internal/each"
	"github.com/birdtable/hatch/internal/ending"
	"github.com/birdtable/hatch/layers"
)

const (
	exitGreen   = 0
	exitRed     = 1
	exitUsage   = 2
	lintTimeout = 10 * time.Minute
	maxOutput   = 16 << 20
	// norow is the planted folder for layers-no-row, which names no row.
	norow = "norow"
	// wantMark leads the rule a planted import must be refused by, at the end of its line.
	wantMark = "// want "
)

const usage = `usage: hatch layers plants --table <layers.yaml> --lint <.golangci.yml> --plants <folder> --golangci-lint <path> [--system <goos>[/<goarch>]]...

hatch layers plants proves the layer rows are red. Each planted package under --plants is named for a row of the
table by its folder, or is norow, and each of its imports the row does not allow ends in "// want <rule>". The
linter, with depguard alone, lints the planted packages, and each issue's file, line and rule must be those of
the want lines, no more and no fewer. The rows of the table (each row's packages), the layers-<path> rules and
the layers-<path>-tests rules of the lint file, the folders layers-no-row leaves out and the planted folders
must be the same folders, and each row a folder of Go files. With --system, the linter then runs depguard alone
over ./... once for each system named, all together, as hatch each does.

Each row's may and std are held to the allow list of its depguard rule too. A strict rule whose files are
**/<path>/** with !$test is the code rule of the row's package at that path, and a strict rule whose files are
**/<path>/** alone, or that is named layers-<path>-tests, is its tests rule. The proof fails, naming the layer, the
rule and each import on one side only, when the row's may and the rule's allow of the module's packages differ,
or the row's std and the rule's allow of standard packages differ. A rule that allows $gostd is not held to std, unless its row is pure, which is named,
and an allow of a library is not read. A row with no such rule, and a rule with no row, say nothing.

Run it from the module's top: --table, --lint and --plants are paths from there, and --plants is a clean
relative path with no "..".

exit codes of hatch layers plants:
  0  every row is proved red, and each system is green
  1  a row is not proved red, a table or lint file does not read, or a system is red
  2  a usage error, or a linter that is not a file
`

// Run is hatch layers plants: it answers the exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("layers plants", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	table := fl.String("table", "", "")
	lint := fl.String("lint", "", "")
	plants := fl.String("plants", "", "")
	bin := fl.String("golangci-lint", "", "")
	var systems []string
	bad := false
	fl.Func("system", "", func(v string) error {
		if !each.ValidSystem(v) || slices.Contains(systems, v) {
			bad = true
			return nil
		}
		systems = append(systems, v)
		return nil
	})
	if err := fl.Parse(args); err != nil || bad || fl.NArg() != 0 || *table == "" || *lint == "" || *plants == "" || *bin == "" ||
		!fs.ValidPath(*plants) || *plants == "." {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	abs, err := filepath.Abs(*bin)
	if err == nil {
		var st os.FileInfo
		if st, err = os.Stat(abs); err == nil && !st.Mode().IsRegular() {
			err = errors.New("not a file")
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: --golangci-lint %s is not a file: %v\n", *bin, err)
		return exitUsage
	}
	if !prove(ctx, *table, *lint, *plants, abs, stdout, stderr) {
		return exitRed
	}
	if len(systems) == 0 {
		return exitGreen
	}
	eachArgs := []string{}
	for _, s := range systems {
		eachArgs = append(eachArgs, "--system", s)
	}
	eachArgs = append(eachArgs, "--", abs, "run", "--config", *lint, "--allow-parallel-runners", "--enable-only", "depguard", "./...")
	return each.Run(ctx, eachArgs, stdout, stderr)
}

// prove is the proof on the planted folder, and whether it holds. What fails it is said on stderr.
func prove(ctx context.Context, table, lint, plants, bin string, stdout, stderr io.Writer) bool {
	data, err := os.ReadFile(table)
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: %v\n", err)
		return false
	}
	t, err := layers.Parse(data)
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: %s: %v\n", table, err)
		return false
	}
	rs := rows(t)
	for _, r := range rs {
		if m, _ := filepath.Glob(filepath.Join(filepath.FromSlash(r), "*.go")); len(m) == 0 {
			fmt.Fprintf(stderr, "layers: the row %s of %s names no folder of Go files\n", r, table)
			return false
		}
	}
	want, err := wants(os.DirFS("."), plants)
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: %v\n", err)
		return false
	}
	if len(want) == 0 {
		fmt.Fprintf(stderr, "layers: no want line under %s, so nothing is proved red\n", plants)
		return false
	}
	dirs := folders(want)
	cfg, err := os.ReadFile(lint)
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: %v\n", err)
		return false
	}
	code, tests, left, err := rules(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: %s: %v\n", lint, err)
		return false
	}
	gs, err := guards(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "hatch layers plants: %s: %v\n", lint, err)
		return false
	}
	if bad := drift(t, gs); len(bad) > 0 {
		fmt.Fprintf(stderr, "layers: the rows of %s and the depguard rules of %s say different imports:\n", table, lint)
		for _, l := range bad {
			fmt.Fprintln(stderr, l)
		}
		return false
	}
	for _, set := range []struct {
		name string
		got  []string
	}{
		{"layers-<path> rules", code},
		{"layers-<path>-tests rules", tests},
		{"folders layers-no-row leaves out", left},
		{"planted folders under " + plants, planted(plants, dirs)},
	} {
		if !differ(stderr, "the "+set.name+" are not the rows of "+table, "rows", rs, set.name, set.got) {
			return false
		}
	}
	lintArgs := []string{"run", "--config", lint, "--allow-parallel-runners", "--enable-only", "depguard"}
	for _, d := range dirs {
		lintArgs = append(lintArgs, "./"+d)
	}
	res, err := proc.Run(ctx, ending.Graced(proc.Cmd{
		Path:      bin,
		Args:      lintArgs,
		Env:       append(os.Environ(), "CGO_ENABLED=0"),
		Timeout:   lintTimeout,
		MaxOutput: maxOutput,
		Drain:     2 * time.Second,
	}))
	if err != nil {
		fmt.Fprintf(stderr, "layers: the linter did not run to its end: %v\n", err)
		return false
	}
	if res.Code != 0 && res.Code != 1 {
		fmt.Fprintf(stderr, "layers: the linter exited %d, so nothing is proved:\n%s%s", res.Code, res.Stdout, res.Stderr)
		return false
	}
	if !differ(stderr, "depguard on the planted packages is not their want lines", "want", want, "got", issues(string(res.Stdout)+string(res.Stderr))) {
		return false
	}
	fmt.Fprintf(stdout, "layers: %d planted imports red, each by its rule\n", len(want))
	return true
}

// rows is the folders the table names, each row's packages, sorted.
func rows(t *layers.Table) []string {
	var out []string
	for _, r := range t.Rows {
		out = append(out, r.Packages...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// wants reads every .go file under root, a folder slash-separated from the top, for its want lines:
// "<file>:<line> <rule>", the file slash-separated from the top, sorted.
func wants(fsys fs.FS, root string) ([]string, error) {
	var out []string
	err := fs.WalkDir(fsys, root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".go") {
			return err
		}
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		n := 0
		for line := range strings.Lines(string(b)) {
			n++
			if i := strings.LastIndex(line, wantMark); i >= 0 {
				out = append(out, fmt.Sprintf("%s:%d %s", name, n, strings.TrimSpace(line[i+len(wantMark):])))
			}
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

// folders is the folders the want lines are in, each once, sorted.
func folders(want []string) []string {
	var out []string
	for _, w := range want {
		file, _, _ := strings.Cut(w, ":")
		out = append(out, path.Dir(file))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// planted is the planted folders below plants that name a row, sorted: every folder but norow's.
func planted(plants string, dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if rest, ok := strings.CutPrefix(d, plants+"/"); ok && rest != norow {
			out = append(out, rest)
		}
	}
	slices.Sort(out)
	return out
}

// leftOut is one of layers-no-row's folders, as its files leave it out.
var leftOut = regexp.MustCompile(`^!\*\*/(.+)/\*\.go$`)

// rules is what the lint file holds of the layer rows: the folders of its layers-<path> rules, of its
// layers-<path>-tests rules, and the folders layers-no-row leaves out, each sorted.
func rules(cfg []byte) (code, tests, left []string, err error) {
	var c struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]struct {
						Files    []string `yaml:"files"`
						ListMode string   `yaml:"list-mode"`
					} `yaml:"rules"`
				} `yaml:"depguard"`
			} `yaml:"settings"`
		} `yaml:"linters"`
	}
	if err := yaml.Unmarshal(cfg, &c); err != nil {
		return nil, nil, nil, err
	}
	for name, r := range c.Linters.Settings.Depguard.Rules {
		rest, ok := strings.CutPrefix(name, "layers-")
		if r.ListMode == "strict" {
			// a strict rule on one folder's glob holds that folder whatever its name: with !$test its code, without it too its tests
			if p, ok := strings.CutPrefix(strings.Join(r.Files, " "), "**/"); ok {
				if p, ok := strings.CutSuffix(p, "/** !$test"); ok && !strings.ContainsAny(p, " *") {
					code = append(code, p)
				} else if p, ok := strings.CutSuffix(p, "/**"); ok && !strings.ContainsAny(p, " *") {
					tests = append(tests, p)
				}
			}
		}
		switch {
		case !ok:
		case rest == "no-row":
			for _, f := range r.Files {
				if m := leftOut.FindStringSubmatch(f); m != nil {
					left = append(left, m[1])
				}
			}
		case strings.HasSuffix(rest, "-tests"):
			tests = append(tests, strings.TrimSuffix(rest, "-tests"))
		default:
			code = append(code, rest)
		}
	}
	slices.Sort(code)
	slices.Sort(tests)
	slices.Sort(left)
	return slices.Compact(code), slices.Compact(tests), left, nil
}

var (
	// issueLine is one issue the linter prints, its file and line first, and fromList the depguard rule
	// it names.
	issueLine = regexp.MustCompile(`^[^ :]+:[0-9]+:`)
	fromList  = regexp.MustCompile(`from list '([^']+)'`)
)

// issues is depguard's report as "<file>:<line> <rule>", the file slash-separated, sorted.
func issues(out string) []string {
	var got []string
	for line := range strings.Lines(out) {
		line = strings.ReplaceAll(strings.TrimRight(line, "\r\n"), `\`, "/")
		if !issueLine.MatchString(line) {
			continue
		}
		m := fromList.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		f := strings.SplitN(line, ":", 3)
		got = append(got, f[0]+":"+f[1]+" "+m[1])
	}
	slices.Sort(got)
	return got
}

// differ says, on stderr, that two lists that should be equal are not, and answers false; it answers true
// when they are equal.
func differ(stderr io.Writer, what, wantName string, want []string, gotName string, got []string) bool {
	if slices.Equal(want, got) {
		return true
	}
	fmt.Fprintf(stderr, "layers: %s\n%s:\n", what, wantName)
	for _, l := range want {
		fmt.Fprintln(stderr, l)
	}
	fmt.Fprintf(stderr, "%s:\n", gotName)
	for _, l := range got {
		fmt.Fprintln(stderr, l)
	}
	return false
}
