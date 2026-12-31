package oscalls

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/census"
)

// A call whose replacement is a test's alone is red in a test file and a report in any other, and
// testing's own TempDir is red by each of the four that have it, through a helper too.
func TestABanInTestsIsRedInTestFilesAlone(t *testing.T) {
	t.Parallel()
	dir := plant(t, map[string]string{
		"a.go": "package a\n\nimport \"os\"\n\nfunc F() {\n\t_ = os.Rename\n\t_ = os.TempDir\n}\n",
		"a_test.go": "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"plant/testkit\"\n)\n\n" +
			"func TestF(t *testing.T) {\n\t_ = os.Rename\n\t_ = os.TempDir\n\t_ = t.TempDir()\n\t_ = testkit.TempDir(t)\n}\n\n" +
			"func BenchmarkF(b *testing.B) { _ = b.TempDir() }\n\n" +
			"func FuzzF(f *testing.F) { _ = f.TempDir() }\n",
		"helper.go":          "package a\n\nimport \"testing\"\n\nfunc dir(t testing.TB) string { return t.TempDir() }\n",
		"testkit/testkit.go": "package testkit\n\nimport \"testing\"\n\nfunc TempDir(testing.TB) string { return \"\" }\n",
	})
	var out, errs bytes.Buffer
	n, err := judge(t.Context(), module{dir: dir, environ: os.Environ(), patterns: []string{"./..."}}, decisions(t), &out, &errs)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a_test.go os.Rename",
		"a_test.go os.TempDir",
		"a_test.go testing.common.TempDir",
		"helper.go testing.TB.TempDir",
	}
	if got := rows(out.String()); !slices.Equal(got, want) || n != 6 {
		t.Errorf("refused %d uses %q, want 6 in %q\n%s", n, got, want, errs.String())
	}
	for _, say := range []string{
		"a.go:6: os.Rename: reported, not red, outside a test file: new content",
		"a.go:7: os.TempDir: reported, not red, outside a test file: take a scratch folder",
		": os.Rename: banned in a test file: new content",
		": os.TempDir: banned in a test file: testkit.SystemTemp",
		": testing.common.TempDir: banned: testing's TempDir",
		"2 uses reported in 2 lines",
	} {
		if !strings.Contains(errs.String(), say) {
			t.Errorf("stderr does not say %q:\n%s", say, errs.String())
		}
	}
}

// A project's ban of a call that is red in test files alone opens the list for the other files, which
// it makes red, and not for a test file, which was red already.
func TestAProjectsBanOfABanInTestsOpensTheOtherFilesAlone(t *testing.T) {
	t.Parallel()
	const one = "package a\n\nimport \"os\"\n\nvar _ = os.Rename\n"
	const two = one + "\nvar _ = os.Rename\n"
	const tests = "package a\n\nimport \"os\"\n\nvar _2 = os.Rename\n"
	dir := committed(t, map[string]string{
		"a.go": one, "a_test.go": tests, "own.txt": "# none yet\n",
		"calls.tsv": "a_test.go\tos.Rename\t1\tthere at the start\n",
	})
	put(t, dir, "a_test.go", tests+"\nvar _3 = os.Rename\n")
	put(t, dir, "a.go", two)
	put(t, dir, "own.txt", "os.Rename ban copy the file\n")
	red, out, errs := run(t, Request{Dir: dir, List: "calls.tsv", Write: "asked for", Project: "own.txt"})
	if !red || !slices.Equal(rows(out), []string{"a_test.go os.Rename"}) {
		t.Errorf("red %v, %q\n%s", red, out, errs)
	}
	data, err := os.ReadFile(filepath.Join(dir, "calls.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "a.go\tos.Rename\t2\t") || !strings.Contains(string(data), "a_test.go\tos.Rename\t1\t") {
		t.Errorf("the list: %q\n%s", data, errs)
	}
}

// A line added by hand names what the census does not hold, so it is stale once the census does; and
// only a ban is added by hand.
func TestAHandLine(t *testing.T) {
	t.Parallel()
	ds, err := parse("os.Rename ban v0.36.0 hand x\nos.NoSuchBan ban v0.36.0 hand y\n")
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := census.OfDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := stale(c, ds, ""); !slices.Equal(got, []string{"os.Rename"}) {
		t.Errorf("stale: %q", got)
	}
	if got := ds["os.NoSuchBan"].text; got != "y" {
		t.Errorf("the text: %q", got)
	}
	for _, line := range []string{
		"os.X allow hand why\n",
		"os.X report v0.36.0 hand x\n",
		"os.X ban-tests v0.36.0 hand x | y\n",
		"os.X ban-tests v0.36.0 no second text\n",
	} {
		if _, err := parse(line); err == nil {
			t.Errorf("%q was taken", line)
		}
	}
}

// What a line says to call instead, in either table, is no call that is itself banned or reported.
func TestNoInsteadNamesABannedCall(t *testing.T) {
	t.Parallel()
	ds := decisions(t)
	banned, texts := []string{"t.TempDir"}, map[string]string{}
	for name, d := range ds {
		if d.kind == allow {
			continue
		}
		texts[name] = d.text + " " + d.elsewhere
		if !strings.HasSuffix(name, ".*") {
			banned = append(banned, name[strings.LastIndex(name, "/")+1:])
		}
	}
	words, err := os.ReadFile(filepath.Join("..", "oscode", "words", "words.txt"))
	if err != nil {
		t.Fatal(err)
	}
	rowsRead := 0
	for line := range strings.Lines(string(words)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "since ") {
			continue
		}
		f := strings.Split(line, " | ")
		if len(f) != 7 {
			t.Errorf("a row of words.txt is passed over: %q", line)
			continue
		}
		texts["words.txt: "+f[0]] = f[6]
		rowsRead++
	}
	if rowsRead == 0 {
		t.Fatal("no row of words.txt was read")
	}
	for of, text := range texts {
		for _, name := range namedBans(ds, banned, text) {
			t.Errorf("%s: says to call %s, which calls.txt bans or reports: %q", of, name, text)
		}
	}
}

// namedBans are the calls text says to make that ds bans or reports: those of banned, and any name
// of a package banned whole that has no line allowing it.
func namedBans(ds map[string]decision, banned []string, text string) []string {
	var out []string
	for _, name := range banned {
		if regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(name) + `($|\W)`).MatchString(text) {
			out = append(out, name)
		}
	}
	for line, d := range ds {
		path, whole := strings.CutSuffix(line, ".*")
		if !whole || d.kind == allow {
			continue
		}
		base := path[strings.LastIndex(path, "/")+1:]
		of := regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(base) + `\.([A-Z]\w*)`)
		for _, m := range of.FindAllStringSubmatch(text, -1) {
			if ds[path+"."+m[2]].kind != allow {
				out = append(out, base+"."+m[2])
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// The check above sees a call of a package banned whole, by the name a text writes it with.
func TestAWholePackagesBanIsSeenInAText(t *testing.T) {
	t.Parallel()
	ds, err := parse("os/user.* ban v0.35.0 ask another\nsyscall.* ban v0.35.0 use a library\nsyscall.Errno allow one type\n")
	if err != nil {
		t.Fatal(err)
	}
	got := namedBans(ds, nil, "call syscall.Kill, or user.Current; a syscall.Errno is fine, and so is the syscall package's doc")
	if want := []string{"syscall.Kill", "user.Current"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// A line that names a release too far past the Go hatch is built with is refused: go1.82 for go1.28
// would never be stale.
func TestAMistypedGoReleaseIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		from, own string
		want      bool
	}{
		{"go1.29", "go1.27.5", false},
		{"go1.30", "go1.27.5", true},
		{"go1.82", "go1.28rc1", true},
		{"go1.28", "devel", false},
	} {
		if got := tooFar(c.from, c.own); got != c.want {
			t.Errorf("tooFar(%s, %s) = %v", c.from, c.own, got)
		}
	}
	_, err := parse("os.NoSuchName allow go1.82 it is the same\n")
	if err == nil || !strings.Contains(err.Error(), "line 1: go1.82 is more than 2 releases past") {
		t.Errorf("parse: %v", err)
	}
}
