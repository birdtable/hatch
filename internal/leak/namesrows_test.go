package leak

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each row of testdata/names-rows.json is one line of a names list: the texts it is found in and those it is not, by
// the class alone and by the matcher, or that the list is refused, with the line's number and nothing of the line.
//
// What it costs when this fails: a push lets a listed name out, or a refusal prints one.
func TestALineOfTheNamesListIsReadAsItsRowSays(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "names-rows.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Entry   string
		Found   []string
		Not     []string
		Refused bool
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		names, err := parseNames("# made up\n" + row.Entry)
		if row.Refused {
			switch {
			case err == nil:
				t.Errorf("%q was not refused", row.Entry)
			case !strings.Contains(err.Error(), "line 2 "):
				t.Errorf("%q: the refusal does not name its line: %v", row.Entry, err)
			case strings.Contains(err.Error(), row.Entry):
				t.Errorf("%q: the refusal holds the line: %v", row.Entry, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", row.Entry, err)
			continue
		}
		m, err := newMatcher(names, true)
		if err != nil {
			t.Fatal(err)
		}
		check := func(text string, want bool) {
			t.Helper()
			alone, err := scan(names, text)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(alone) > 0; got != want {
				t.Errorf("%q in %q by the class: found %v, want %v", row.Entry, text, got, want)
			}
			all, err := scanPiece(t.Context(), []*matcher{m}, text)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(all[0]) > 0; got != want {
				t.Errorf("%q in %q by the matcher: found %v, want %v", row.Entry, text, got, want)
			}
		}
		for _, text := range row.Found {
			check(text, true)
		}
		for _, text := range row.Not {
			check(text, false)
		}
	}
}

// A refusal says which kind of thing the line holds, in fixed words, so that whoever keeps the list knows what to
// change.
//
// What it costs when this fails: a list is refused and its keeper is sent after the wrong thing.
func TestARefusedLineSaysItsKind(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string]string{
		`\p{L}quill`:  unreadEscape,
		`\uD83Dquill`: unreadEscape,
		`(?i)quill`:   unreadFlag,
		`[[]quill`:    unreadOpen,
		`[]x]quill`:   unreadClose,
		`[\w\W]quill`: unreadSet,
		`quill(?!$)`:  "has an anchor this check cannot read",
		`(?-i:\p)$`:   unreadFlag,
		`^quill(zork`: "is not a regular expression this check can read",
	} {
		_, err := parseNames(entry)
		if want := "line 1 of the names list " + want; err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %s", entry, err, want)
		}
	}
}
