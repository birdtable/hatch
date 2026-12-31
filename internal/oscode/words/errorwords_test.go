package words

import (
	"slices"
	"strings"
	"testing"
)

func TestASystemsErrorWordsAreAHitOnlyWhereTheyAreMatched(t *testing.T) {
	t.Parallel()
	all, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"a strings call":       {`_ = strings.Contains(err.Error(), "No such file")`, []string{"error-no-such-file"}},
		"equality":             {`_ = err.Error() != "context canceled"`, []string{"error-canceled"}},
		"a case":               {`switch out { case "Access is denied.": }`, []string{"error-access-is-denied"}},
		"output as bytes":      {`_ = bytes.Contains(out, []byte("broken pipe"))`, []string{"error-broken-pipe"}},
		"a named constant":     {`const gone = "path escapes from parent"; _ = strings.HasSuffix(out, gone)`, []string{"error-path-escapes"}},
		"joined to a value":    {`_ = strings.Contains(err.Error(), out+": not a directory")`, []string{"error-not-a-directory"}},
		"text the file makes":  {`_ = strings.Contains(errors.New("open: permission denied").Error(), "permission denied")`, nil},
		"text of our own":      {`_ = strings.Contains(err.Error(), "held by another run")`, nil},
		"written, not matched": {`_ = errors.New("permission denied")`, nil},
	} {
		src := "package p\nimport (\"bytes\"; \"errors\"; \"strings\")\nfunc f(err error, out string) {\n" + tc.body + "\n}\n"
		f, perr := parseGo("p/a.go", []byte(src))
		if perr != nil {
			t.Fatal(name, perr)
		}
		hits, _ := scanGo(all, []goFile{f})
		var got []string
		for _, h := range hits {
			got = append(got, h.id)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: hits %q, want %q", name, got, tc.want)
		}
	}
}

// No row for a system's error words advises a name of the syscall package.
//
// What it costs when this fails: who follows the message is red again, on the import and on the call.
func TestNoErrorRowAdvisesSyscall(t *testing.T) {
	t.Parallel()
	all, err := table(builtinWords)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range all {
		if w.match == matchError && strings.Contains(w.use, "syscall.") {
			t.Errorf("%s advises %q", w.id, w.use)
		}
	}
}
