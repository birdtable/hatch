package leak

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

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

// An id of each class of the shared patterns that has a word edge is found beside a letter outside ASCII, by the plain
// scan and by the matcher, and is still not found inside a longer ASCII word. The last row is a line of 256 KiB, which
// no match may take past its limit; at 1 MiB a linear one comes near it under the race detector.
//
// What it costs when this fails: a push lets an id out that the pull request's check refuses when it is public.
func TestASharedPatternsIDIsFoundBesideALetterOutsideASCII(t *testing.T) {
	t.Parallel()
	cs := mustClasses(t)
	m, err := newMatcher(cs, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(cs []class, m *matcher, label, text, want string) {
		t.Helper()
		plain, err := scan(cs, text)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if got := classNames(plain); got != want {
			t.Errorf("%s: got %q, want %q", label, got, want)
		}
		all, err := scanPiece(t.Context(), []*matcher{m}, text)
		if err != nil {
			t.Fatalf("%s by the matcher: %v", label, err)
		}
		if got := classNames(all[0]); got != want {
			t.Errorf("%s by the matcher: got %q, want %q", label, got, want)
		}
	}
	// Each id is written with a ! inside, so this file holds nothing the check refuses.
	var line []string
	var classes []string
	for _, c := range []struct{ class, id string }{
		{"decision", "P!D-225"},
		{"session", "ses!sion_0123456789abcdefXY"},
		{"agent", "con!sole-3"},
		{"private", "github.com/acme/thing-priv!ate"},
		{"plan", "g!1.2"},
		{"milestone", "G!12"},
		{"bare-decision", "D!34"},
	} {
		id := strings.ReplaceAll(c.id, "!", "")
		for _, text := range []string{"é" + id, id + "é", "中" + id + "中"} {
			check(cs, m, c.class+" in "+strconv.Quote(text), text, c.class)
		}
		check(cs, m, c.class+" inside a longer word", "x"+id+"x", "")
		line, classes = append(line, "é"+id+"é"), append(classes, c.class)
	}
	// The long line is read by the class under test alone: the limit is each match's own, and the classes with no word
	// edge would only add their time under the race detector.
	for i := range line {
		one := slices.DeleteFunc(slices.Clone(cs), func(c class) bool { return c.name != classes[i] })
		om, err := newMatcher(one, false)
		if err != nil {
			t.Fatal(err)
		}
		long := strings.Repeat("zé ", 1<<16) + line[i]
		check(one, om, classes[i]+" at the end of a line of 256 KiB", long, classes[i])
	}
}

// longLineLimit is the limit of a match in the test below, in place of a push's matchTimeout: no runner is so slow that
// a match whose time grows with its line passes it, and one whose time grows with the square of the line, billions of
// steps here, is past it on any. So the test says the same on a slow runner and a fast one.
const longLineLimit = time.Minute

// Every class of the shared patterns reads a long line to its end, by the plain scan and by the matcher: one unbroken
// run of word characters, as base64 is, short runs with no @, the unbroken run ending in an address, and a line of @s.
//
// What it costs when this fails: a push with one long line is held, or ends red on the limit of a match.
func TestEverySharedPatternReadsALongLineInItsTime(t *testing.T) {
	t.Parallel()
	cs := mustClasses(t)
	for i := range cs {
		cs[i].re.MatchTimeout = longLineLimit
		if cs[i].lead != nil {
			cs[i].lead.at.MatchTimeout = longLineLimit
		}
	}
	m, err := newMatcher(cs, false)
	if err != nil {
		t.Fatal(err)
	}
	if m.any != nil {
		m.any.MatchTimeout = longLineLimit
	}
	run := strings.Repeat("Ab0+", 1<<16)
	for _, c := range []struct{ name, text, want string }{
		{"one unbroken run of 256 KiB", run, ""},
		{"short runs over 256 KiB", strings.Repeat("zé ", 1<<16), ""},
		{"one unbroken run of 256 KiB that ends in an address", run + "@" + "mail.io", "email"},
		{"a line of 256 KiB of @s", strings.Repeat("a@", 1<<17), ""},
	} {
		plain, err := scan(cs, c.text)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if got := classNames(plain); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		all, err := scanPiece(t.Context(), []*matcher{m}, c.text)
		if err != nil {
			t.Errorf("%s by the matcher: %v", c.name, err)
		} else if got := classNames(all[0]); got != c.want {
			t.Errorf("%s by the matcher: got %q, want %q", c.name, got, c.want)
		}
	}
}
