package oscalls

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/census"
	"github.com/birdtable/hatch/internal/gittest"
	"github.com/birdtable/hatch/internal/testgit"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	ident := []string{"-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}
	testgit.Out(t, dir, append(ident, args...)...)
}

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// committed is a plant in a repository whose main holds it, with the branch work checked out.
func committed(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := plant(t, files)
	gittest.Init(t, dir, "-b", "main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "planted")
	git(t, dir, "switch", "-q", "-c", "work")
	return dir
}

// land puts what the work tree holds on main too.
func land(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "landed")
	git(t, dir, "branch", "-q", "-f", "main", "HEAD")
}

// calls1, calls2 and calls3 use a banned call once, twice and three times.
const (
	calls1 = "package a\n\nimport \"os\"\n\nvar _ = os.Chdir\n"
	calls2 = calls1 + "\nvar _ = os.Chdir\n"
	calls3 = calls2 + "\nvar _ = os.Chdir\n"
)

// run is Check on the whole module in dir: what it answered and what it wrote.
func run(t *testing.T, q Request) (red bool, out, errs string) {
	t.Helper()
	var o, e bytes.Buffer
	q.Environ, q.Base = os.Environ(), "main"
	red, err := Check(t.Context(), q, &o, &e)
	if err != nil {
		t.Fatal(err)
	}
	return red, o.String(), e.String()
}

func TestTheListOnlyFalls(t *testing.T) {
	t.Parallel()
	dir := committed(t, map[string]string{"a.go": calls2})
	q := Request{Dir: dir, List: "calls.tsv", Write: "there at the start"}
	if red, out, errs := run(t, q); red || out != "" {
		t.Fatalf("the first list: red %v\n%s%s", red, out, errs)
	}
	land(t, dir)
	q.Write = ""
	if red, out, errs := run(t, q); red {
		t.Fatalf("what the list holds: red\n%s%s", out, errs)
	}

	put(t, dir, "a.go", calls3)
	if red, out, errs := run(t, q); !red || !slices.Equal(rows(out), []string{"a.go os.Chdir"}) {
		t.Errorf("one use more: red %v, %q\n%s", red, out, errs)
	}
	q.Write = "asked for"
	if red, _, errs := run(t, q); !red {
		t.Errorf("a rewrite took one use more\n%s", errs)
	}

	git(t, dir, "checkout", "-q", "--", "calls.tsv")
	put(t, dir, "a.go", calls1)
	q.Write = ""
	if red, _, errs := run(t, q); !red || !strings.Contains(errs, "lower the line") {
		t.Errorf("one use fewer: red %v\n%s", red, errs)
	}
}

func TestAProjectAddsBansAndNothingElse(t *testing.T) {
	t.Parallel()
	const getwd = "package a\n\nimport \"os\"\n\nvar _ = os.Getwd\n"
	dir := committed(t, map[string]string{"a.go": getwd, "calls.tsv": ""})
	q := Request{Dir: dir, List: "calls.tsv", Project: "own.txt"}
	put(t, dir, "own.txt", "os.Getwd ban take the folder as a parameter\n")
	red, out, errs := run(t, q)
	if !red || !slices.Equal(rows(out), []string{"a.go os.Getwd"}) {
		t.Errorf("the project's ban: red %v, %q\n%s", red, out, errs)
	}
	q.Write = "asked for"
	if red, out, errs := run(t, q); red {
		t.Errorf("the change that bans adds its lines: red\n%s%s", out, errs)
	}

	put(t, dir, "own.txt", "os.Chdir allow we like it\n")
	var o, e bytes.Buffer
	q.Environ, q.Base = os.Environ(), "main"
	if _, err := Check(t.Context(), q, &o, &e); err == nil || !strings.Contains(err.Error(), "os.Chdir allow") {
		t.Errorf("an allow in a project's file: %v", err)
	}
}

func TestAProjectsTagsAreRead(t *testing.T) {
	t.Parallel()
	dir := committed(t, map[string]string{
		"a.go":    "package a\n",
		"b.go":    "//go:build machine\n\npackage a\n\nimport \"os\"\n\nvar _ = os.Chdir\n",
		"own.txt": "tag machine\n",
	})
	if _, out, errs := run(t, Request{Dir: dir}); !slices.Equal(rows(out), []string{"b.go unread"}) {
		t.Errorf("without the tag: %q\n%s", out, errs)
	}
	if _, out, errs := run(t, Request{Dir: dir, Project: "own.txt"}); !slices.Equal(rows(out), []string{"b.go os.Chdir"}) {
		t.Errorf("with the tag: %q\n%s", out, errs)
	}
}

// The plant of a new Go: an identifier new in the census, used before the move and used anew in the
// change that makes it.
func TestAMoveOfGoAddsWhatIsNewInTheCensus(t *testing.T) {
	t.Parallel()
	const one = "package a\n\nimport \"os\"\n\nvar _ = os.Chown\n"
	dir := committed(t, map[string]string{"a.go": one, "calls.tsv": ""})
	put(t, dir, "go.mod", "module plant\n\ngo 1.26\n")
	land(t, dir)
	put(t, dir, "go.mod", "module plant\n\ngo 1.27.4\n")
	put(t, dir, "a.go", one+"\nvar _ = os.Chown\n")

	held := func(earlier *census.Census, fail error) (problems []string, errs string) {
		var e bytes.Buffer
		ds := decisions(t, "os.Chown")
		f, err := find(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, ds, &e)
		if err != nil {
			t.Fatal(err)
		}
		q := Request{Dir: dir, List: "calls.tsv", Base: "main", Write: "asked for"}
		q.earlier = func(_ context.Context, release string) (*census.Census, error) {
			if release != "go1.26.0" {
				t.Errorf("the census of %s was asked for, want go1.26.0", release)
			}
			return earlier, fail
		}
		got, err := hold(t.Context(), q, f, ds, project{}, &e)
		if err != nil {
			t.Fatal(err)
		}
		return got.Problems, e.String()
	}
	list := func() string {
		data, err := os.ReadFile(filepath.Join(dir, "calls.tsv"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	had := &census.Census{Differ: []census.Ident{{Name: "os.Chown"}}}
	if held(had, nil); list() != "" {
		t.Errorf("an identifier the earlier Go held too was added: %q", list())
	}
	if _, errs := held(nil, errors.New("no network")); list() != "" || !strings.Contains(errs, "cannot be taken") {
		t.Errorf("with no earlier census the list is %q and stderr %s", list(), errs)
	}
	problems, errs := held(&census.Census{}, nil)
	if len(problems) != 0 || !strings.HasPrefix(list(), "a.go\tos.Chown\t2\tundecided at go") {
		t.Errorf("new in the census: list %q, problems %q\n%s", list(), problems, errs)
	}
}

func TestGoReleaseOfAModfile(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"module a\n":                                  "",
		"module a\n\ngo 1.26\n":                       "go1.26.0",
		"module a\n\ngo 1.27.4\n":                     "go1.27.4",
		"module a\n\ngo 1.27rc1\n":                    "go1.27rc1",
		"module a\n\ngo 1.26\n\ntoolchain go1.27.4\n": "go1.27.4",
	} {
		if got := goRelease([]byte(text)); got != want {
			t.Errorf("%q asks for %q, want %q", text, got, want)
		}
	}
}

// A call nothing of ours covers is named and counted and is not red, and a project may ban it.
func TestAReportIsNotRed(t *testing.T) {
	t.Parallel()
	dir := committed(t, map[string]string{
		"a.go":    "package a\n\nimport \"os\"\n\nvar _ = os.Chmod\n",
		"own.txt": "os.Chmod ban copy the file\n",
	})
	red, out, errs := run(t, Request{Dir: dir})
	if red || out != "" || !strings.Contains(errs, "a.go:5: os.Chmod: reported, not red") ||
		!strings.Contains(errs, "1 uses reported in 1 lines") {
		t.Errorf("a report: red %v, %q\n%s", red, out, errs)
	}
	if red, out, errs := run(t, Request{Dir: dir, Project: "own.txt"}); !red || !slices.Equal(rows(out), []string{"a.go os.Chmod"}) {
		t.Errorf("a report the project bans: red %v, %q\n%s", red, out, errs)
	}
}

func TestAMovedProjectFileOpensNothing(t *testing.T) {
	t.Parallel()
	const getwd = "package a\n\nimport \"os\"\n\nvar _ = os.Getwd\n"
	const bans = "os.Getwd ban take the folder as a parameter\n"
	dir := committed(t, map[string]string{"a.go": getwd, "own.txt": bans})
	q := Request{Dir: dir, List: "calls.tsv", Project: "own.txt", Write: "there at the start"}
	if red, out, errs := run(t, q); red {
		t.Fatalf("the first list: red\n%s%s", out, errs)
	}
	land(t, dir)

	put(t, dir, "a.go", getwd+"\nvar _ = os.Getwd\n")
	git(t, dir, "mv", "own.txt", "x.txt")
	q.Project = "x.txt"
	if red, out, errs := run(t, q); !red || !slices.Equal(rows(out), []string{"a.go os.Getwd"}) || strings.Contains(errs, "removes") {
		t.Errorf("a renamed file: red %v, %q\n%s", red, out, errs)
	}

	git(t, dir, "rm", "-q", "-f", "x.txt")
	put(t, dir, "y.txt", strings.Repeat("# nothing of the old file's text\n", 9)+bans)
	git(t, dir, "add", "y.txt")
	q.Project = "y.txt"
	if red, _, errs := run(t, q); !red || !strings.Contains(errs, "own.txt, which this change removes") {
		t.Errorf("a file git does not pair: red %v\n%s", red, errs)
	}
}

func TestAProjectsBanOfARedCallOpensNothing(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"os.Chdir ban x\n", "os.* ban x\n"} {
		dir := committed(t, map[string]string{"a.go": calls1, "own.txt": "# none yet\n"})
		q := Request{Dir: dir, List: "calls.tsv", Write: "there at the start"}
		if red, out, errs := run(t, q); red {
			t.Fatalf("the first list: red\n%s%s", out, errs)
		}
		land(t, dir)
		put(t, dir, "a.go", calls2)
		put(t, dir, "own.txt", line)
		q.Project, q.Write = "own.txt", "asked for"
		if red, out, errs := run(t, q); !red || !slices.Equal(rows(out), []string{"a.go os.Chdir"}) {
			t.Errorf("%q over a call hatch bans: red %v, %q\n%s", line, red, out, errs)
		}
	}
}

func TestAProjectsBanOfAnUndecidedCallOpensNothing(t *testing.T) {
	t.Parallel()
	const one = "package a\n\nimport \"os\"\n\nvar _ = os.Chown\n"
	const line = "a.go\tos.Chown\t1\tthere at the start\n"
	dir := committed(t, map[string]string{"a.go": one, "calls.tsv": line, "own.txt": "# none yet\n"})
	put(t, dir, "a.go", one+"\nvar _ = os.Chown\n")
	put(t, dir, "own.txt", "os.Chown ban x\n")
	own, err := parseProject("os.Chown ban x\n")
	if err != nil {
		t.Fatal(err)
	}
	var e bytes.Buffer
	hatch := decisions(t, "os.Chown")
	ds := own.over(hatch)
	f, err := find(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, ds, &e)
	if err != nil {
		t.Fatal(err)
	}
	f.redAlready = redAlready(f.census, hatch)
	q := Request{Dir: dir, List: "calls.tsv", Base: "main", Write: "asked for", Project: "own.txt"}
	if _, err := hold(t.Context(), q, f, ds, own, &e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "calls.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != line {
		t.Errorf("a ban of an undecided call took a use onto the list: %q\n%s", data, e.String())
	}
}

func TestUnreadIsNoNameToBan(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"unread ban x\n", "unread.* ban x\n"} {
		if _, err := parseProject(line); err == nil {
			t.Errorf("%q was taken", line)
		}
	}
}

func TestABanThatNamesNothingIsSaid(t *testing.T) {
	t.Parallel()
	dir := committed(t, map[string]string{
		"a.go":    "package a\n\nimport \"strings\"\n\nvar _ = strings.ToUpper\n",
		"own.txt": "strings.ToUpper ban no\nstrings.ToUper ban no\n",
	})
	_, _, errs := run(t, Request{Dir: dir, Project: "own.txt"})
	if !strings.Contains(errs, "bans strings.ToUper,") || strings.Contains(errs, "bans strings.ToUpper,") {
		t.Errorf("a misspelt ban beside a met one:\n%s", errs)
	}
}

func TestAProjectsBanStandsOverAnAllowAndAReport(t *testing.T) {
	t.Parallel()
	const uses = "package a\n\nimport \"os\"\n\nvar (\n\t_ = os.Hostname\n\t_ = os.Chmod\n)\n"
	want := []string{"a.go os.Hostname", "a.go os.Chmod"}
	for _, bans := range []string{"os.Hostname ban no\nos.Chmod ban no\n", "os.* ban no\n"} {
		dir := committed(t, map[string]string{"a.go": uses, "own.txt": bans})
		red, out, errs := run(t, Request{Dir: dir, Project: "own.txt"})
		if !red || !slices.Equal(rows(out), want) || !strings.Contains(errs, " 0 undecided") {
			t.Errorf("%q: red %v, %q\n%s", bans, red, out, errs)
		}
	}
}
