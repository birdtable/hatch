package leak

import "testing"

// A listed name beside a letter outside ASCII is found, as the shared check finds it, and a name that starts or ends
// with such a letter is still found.
//
// What it costs when this fails: a push lets a listed name out.
func TestAListedNameBesideALetterOutsideASCIIIsFound(t *testing.T) {
	t.Parallel()
	names, err := parseNames("\\bzorblax\\b\n\\bÉmile\\b\n\\bquu+x\\b\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"ézorblax", "zorblax中", "by Émile today", "équuux"} {
		hits, err := scan(names, text)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 {
			t.Errorf("%q: %d hits, want 1", text, len(hits))
		}
		m, err := newMatcher(names, true)
		if err != nil {
			t.Fatal(err)
		}
		all, err := scanPiece(t.Context(), []*matcher{m}, text)
		if err != nil {
			t.Fatal(err)
		}
		if len(all[0]) != 1 {
			t.Errorf("%q by the matcher: %d hits, want 1", text, len(all[0]))
		}
	}
}
