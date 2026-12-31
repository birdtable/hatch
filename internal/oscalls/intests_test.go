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
		"a.go": "package a\n\nimport \"os\"\n\nfunc F() {\n\t_ = os.Link\n\t_ = os.TempDir\n}\n",
		"a_test.go": "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n\n\t\"plant/testkit\"\n)\n\n" +
			"func TestF(t *testing.T) {\n\t_ = os.Link\n\t_ = os.TempDir\n\t_ = t.TempDir()\n\t_ = testkit.TempDir(t)\n}\n\n" +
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
		"a_test.go os.Link",
		"a_test.go os.TempDir",
		"a_test.go testing.common.TempDir",
		"helper.go testing.TB.TempDir",
	}
	if got := rows(out.String()); !slices.Equal(got, want) || n != 6 {
		t.Errorf("refused %d uses %q, want 6 in %q\n%s", n, got, want, errs.String())
	}
	for _, say := range []string{
		"a.go:6: os.Link: reported, not red, outside a test file: nothing of ours",
		"a.go:7: os.TempDir: reported, not red, outside a test file: take a scratch folder",
		": os.Link: banned in a test file: testkit.HardLink",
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
	const one = "package a\n\nimport \"os\"\n\nvar _ = os.Link\n"
	const two = one + "\nvar _ = os.Link\n"
	const tests = "package a\n\nimport \"os\"\n\nvar _2 = os.Link\n"
	dir := committed(t, map[string]string{
		"a.go": one, "a_test.go": tests, "own.txt": "# none yet\n",
		"calls.tsv": "a_test.go\tos.Link\t1\tthere at the start\n",
	})
	put(t, dir, "a_test.go", tests+"\nvar _3 = os.Link\n")
	put(t, dir, "a.go", two)
	put(t, dir, "own.txt", "os.Link ban copy the file\n")
	red, out, errs := run(t, Request{Dir: dir, List: "calls.tsv", Write: "asked for", Project: "own.txt"})
	if !red || !slices.Equal(rows(out), []string{"a_test.go os.Link"}) {
		t.Errorf("red %v, %q\n%s", red, out, errs)
	}
	data, err := os.ReadFile(filepath.Join(dir, "calls.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "a.go\tos.Link\t2\t") || !strings.Contains(string(data), "a_test.go\tos.Link\t1\t") {
		t.Errorf("the list: %q\n%s", data, errs)
	}
}

// A line added by hand names what the census does not hold, so it is stale once the census does; and
// only a ban is added by hand.
func TestAHandLine(t *testing.T) {
	t.Parallel()
	ds, err := parse("os.Link ban v0.36.0 hand x\nos.NoSuchBan ban v0.36.0 hand y\n")
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := census.OfDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	if got := stale(c, ds, ""); !slices.Equal(got, []string{"os.Link"}) {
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
		if f := strings.Split(line, "|"); len(f) == 7 && !strings.HasPrefix(line, "#") {
			texts["words.txt: "+strings.TrimSpace(f[0])] = f[6]
			rowsRead++
		}
	}
	if rowsRead == 0 {
		t.Fatal("no row of words.txt was read")
	}
	for _, name := range banned {
		named := regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(name) + `($|\W)`)
		for of, text := range texts {
			if named.MatchString(text) {
				t.Errorf("%s: says to call %s, which calls.txt bans or reports: %q", of, name, text)
			}
		}
	}
}
