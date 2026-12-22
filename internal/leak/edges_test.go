package leak

import "testing"

// A line of the names list is found by either word edge, the shared check's or Go's: a name beside a letter outside
// ASCII, and a name that starts or ends with such a letter, whether or not the line holds it.
//
// What it costs when this fails: a push lets a listed name out.
func TestAListedNameIsFoundByEitherWordEdge(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ line, text string }{
		{`\bzorblax\b`, "ézorblax"},
		{`\bzorblax\b`, "zorblax中"},
		{`\bquu+x\b`, "équuux"},
		{`\bÉmile\b`, "by Émile today"},
		{`\bÉmile\b`, "by Émile中"},
		{`\bJos\u00e9\b`, "by José today"},
		{`\bJos\u00e9\b`, "by José"},
		{`\bJos.\b`, "by José today"},
		{`\bJos.\b`, "by José"},
		{`\bJos\S\b`, "by José today"},
		{`\bJos\S\b`, "by José"},
	} {
		names, err := parseNames(c.line)
		if err != nil {
			t.Fatal(err)
		}
		text := c.text
		hits, err := scan(names, text)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 {
			t.Errorf("%s in %q: %d hits, want 1", c.line, text, len(hits))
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
			t.Errorf("%s in %q by the matcher: %d hits, want 1", c.line, text, len(all[0]))
		}
	}
}
