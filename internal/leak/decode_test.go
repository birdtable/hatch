package leak

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each row of testdata/names-codes.json is one line of a names list, one line of text, and whether the list finds it.
//
// What it costs when this fails: a push lets a listed name out written in codes, or an ordinary line is refused, or
// this check and the shared one read one line two ways.
func TestALineWrittenInCodesIsReadAsItsRowSays(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "names-codes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Entry, Text string
		Found       bool
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		names, err := parseNames(row.Entry)
		if err != nil {
			t.Errorf("%q: %v", row.Entry, err)
			continue
		}
		hits, err := scan(names, row.Text)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(hits) > 0; got != row.Found {
			t.Errorf("%q in %q: found %v, want %v", row.Entry, row.Text, got, row.Found)
		}
	}
}

// A line has the hits of the reading with more of them, so a name both readings find is counted once; and the classes
// of patterns.json read a line as it stands alone.
//
// What it costs when this fails: one name is reported twice, or public-text refuses what the shared check passes.
func TestTheSecondReadingIsTheNamesListsAlone(t *testing.T) {
	t.Parallel()
	names, err := parseNames("zorkmid")
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]int{
		"zorkmid %41":            1,
		"zorkmid zork%6Did":      2,
		"zork%6Did zork%6Did":    2,
		"zorkmid\nzork%6Did\nno": 2,
		"zork%6Did zork%256Did":  2,
	} {
		hits, err := scan(names, text)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != want {
			t.Errorf("%q: %d hits, want %d", text, len(hits), want)
		}
	}
	patterns, err := loadClasses(patternsJSON)
	if err != nil {
		t.Fatal(err)
	}
	// The home path of percommit_test.go, one of its letters written as a code.
	hits, err := scan(patterns, strings.Replace(plantedHome, "Users", "User%73", 1))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Errorf("a pattern of patterns.json read a code: %d hits", len(hits))
	}
}

// A path that holds a listed name only when decoded is a hit: names refuses it by its number, public-text numbers it
// too when it finds something else in the file, and neither form is printed.
//
// What it costs when this fails: the log of a check prints the name, in codes anyone reads.
func TestAPathThatHoldsANameInCodesIsNumberedAndNeverPrinted(t *testing.T) {
	t.Parallel()
	coded := "zork%6Did"
	for _, step := range []struct{ name, text, want string }{
		{"names", "fine\n", "the path of file 1 of the diff: a name on the private list"},
		{"public-text", plantedHome, "file 1 of the diff, line 1: a home folder path"},
	} {
		dir, _ := based(t, nil)
		apply(t, dir, "add", map[string]*string{coded + ".txt": new(step.text)})
		code, out, errb := steppedPush(t, dir, "", step.name)
		unprinted(t, 1, code, out+errb, step.name+" refused", step.want)
		if strings.Contains(out+errb, coded) {
			t.Errorf("%s printed a path that holds a listed name in codes:\n%s%s", step.name, out, errb)
		}
	}
}

// The names step reads an added line and a commit's message with their codes decoded. A file git calls binary, here
// for one NUL, is read as it stands.
//
// What it costs when this fails: a push publishes a listed name written in codes, or a binary file is decoded and
// this check and the shared one differ.
func TestTheNamesStepDecodesTextAndNoBinaryFile(t *testing.T) {
	t.Parallel()
	coded := "say zork%6Did here\n"
	dir, _ := based(t, nil)
	apply(t, dir, `add zork\x6did`, map[string]*string{"a.txt": &coded})
	code, out, errb := steppedPush(t, dir, "", "names")
	unprinted(t, 1, code, out+errb, "names refused", "a.txt, line 1: a name on the private list", "message line 1: a name on the private list")

	dir, _ = based(t, nil)
	apply(t, dir, "add", map[string]*string{"a.bin": new("\x00" + coded)})
	code, out, errb = steppedPush(t, dir, "", "names")
	if code != exitOK {
		t.Fatalf("exit %d, want %d:\n%s%s", code, exitOK, out, errb)
	}
}

// The names step finds a name with a slash where an added line and a commit's message write the slash another way.
//
// What it costs when this fails: a push publishes a listed name whose slash is written with a backslash or a code.
func TestTheNamesStepReadsASlashWrittenAnotherWay(t *testing.T) {
	t.Parallel()
	list := filepath.Join(t.TempDir(), "names")
	if err := os.WriteFile(list, []byte("quill/zork\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, _ := based(t, nil)
	apply(t, dir, "add quill&sol;zork", map[string]*string{"a.txt": new("say quill\\/zork here\n")})
	code, out, errb := stepped(t, dir, []string{"names"}, RefsVar+"="+git(t, dir, "rev-parse", "HEAD")+":"+strings.Repeat("0", 40), "NAMES_FILE="+list)
	unprinted(t, 1, code, out+errb, "names refused", "a.txt, line 1: a name on the private list", "message line 1: a name on the private list")
}
