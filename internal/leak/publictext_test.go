package leak

import (
	"strings"
	"testing"
)

func mustClasses(t *testing.T) []class {
	t.Helper()
	cs, err := loadClasses(patternsJSON)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func classNames(hs []hit) string {
	var out []string
	for _, h := range hs {
		out = append(out, h.cls.name)
	}
	return strings.Join(out, ",")
}

// The strings are joined at run time so this file holds none of what the check refuses.
func TestScanClasses(t *testing.T) {
	t.Parallel()
	cs := mustClasses(t)
	for _, c := range []struct{ text, want string }{
		{"see /Us" + "ers/jane/work/x", "home"},
		{"see /Us" + "ers/<user>/x", ""},
		{"C:\\Us" + "ers\\jane\\x", "home"},
		{"write to jane@corp" + ".io now", "email"},
		{"jane@exam" + "ple.com", ""},
		{"1234+jane@users.noreply.github.com", ""},
		{"see PD" + "-225 for it", "decision"},
		{"BSD-3 licence", ""},
		{"claude.ai/code/ses" + "sion_abc", "session"},
		{"plain text", ""},
	} {
		hs, err := scan(cs, c.text)
		if err != nil {
			t.Fatal(err)
		}
		if got := classNames(hs); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

func TestScanDiffPlacesLinesAndPaths(t *testing.T) {
	t.Parallel()
	cs := mustClasses(t)
	diff := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,0 +5,2 @@\n+fine\n+see PD" + "-225\n" +
		"diff --git a/PD" + "-225.txt b/PD" + "-225.txt\n--- /dev/null\n+++ b/PD" + "-225.txt\n@@ -0,0 +1 @@\n+ok\n"
	files, hits, err := scanDiff(cs, diff)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || len(hits) != 2 {
		t.Fatalf("files %v hits %v", files, hits)
	}
	if hits[0].file != 0 || hits[0].line != 6 {
		t.Errorf("first hit %+v, want file 0 line 6", hits[0])
	}
	if hits[1].file != 1 || hits[1].line != 0 {
		t.Errorf("second hit %+v, want the path of file 1", hits[1])
	}
}

func TestScanDiffRefusesShortHunk(t *testing.T) {
	t.Parallel()
	cs := mustClasses(t)
	if _, _, err := scanDiff(cs, "+++ b/a\n@@ -1 +1,3 @@\n+one\ndiff --git a b\n"); err == nil {
		t.Fatal("a hunk shorter than its header must be an error")
	}
}

func TestUnquote(t *testing.T) {
	t.Parallel()
	if got := unquote(`"b/caf\303\251.txt"`); got != "b/café.txt" {
		t.Errorf("got %q", got)
	}
	if got := unquote("b/plain"); got != "b/plain" {
		t.Errorf("got %q", got)
	}
}

func TestLoadClassesRefusals(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`{"version":2,"classes":[{"name":"a","what":"w","pattern":"x"}]}`,
		`{"version":1,"classes":[]}`,
		`{"version":1,"classes":[{"name":"a","what":"w","pattern":"("}]}`,
		`{"version":1,"classes":[{"name":"a","what":"w","pattern":"x"},{"name":"a","what":"w","pattern":"y"}]}`,
		`{"version":1,"classes":[{"name":"a","what":"w","pattern":"x","flags":"g"}]}`,
	} {
		if _, err := loadClasses([]byte(text)); err == nil {
			t.Errorf("%s: want a refusal", text)
		}
	}
}
