package namelist

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// The tests build their own lists from made-up words: no test reads a real
// list, and none holds a name that is anyone's.
const (
	wordOne  = "quillfax"
	wordTwo  = "Brindle Ostrava"
	wordNon  = "Zoë Krüger"
	wordGlue = "vexhollow"
)

// listOf is a list of the names, each as Lines writes it.
func listOf(t *testing.T, count bool, ns ...string) *List {
	t.Helper()
	var b strings.Builder
	for _, n := range ns {
		ls, err := Lines(n, count)
		if err != nil {
			t.Fatal("Lines refused a name of the test")
		}
		b.WriteString(strings.Join(ls, "\n") + "\n")
	}
	l, err := Read([]byte(b.String()))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return l
}

func TestTheMatcherFindsEachShapeOfName(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		count bool
		list  string
		text  string
	}{
		{"a multi-word row, spaced", false, wordTwo, "see brindle ostrava here"},
		{"a multi-word row, run together", false, wordTwo, "BrindleOstrava"},
		{"a multi-word row, split by case", false, wordTwo, "brindleOstrava"},
		{"a word glued in lower case, with a count", true, wordGlue, "xxx" + wordGlue + "yyy"},
		{"a hyphen-joined word", false, "brindle-ostrava", "brindle-ostrava"},
		{"a non-ASCII word", false, wordNon, "by zoë krüger"},
		{"a name across a line break", false, wordTwo, "brindle\nostrava"},
	}
	for _, c := range cases {
		l := listOf(t, c.count, c.list)
		if len(l.Find(c.text)) == 0 {
			t.Errorf("%s: not found", c.name)
		}
		if len(l.Find("an ordinary line of text")) != 0 {
			t.Errorf("%s: a clean line was flagged", c.name)
		}
	}
}

func TestAGluedWordIsNotFoundWithoutACount(t *testing.T) {
	t.Parallel()
	if ms := listOf(t, false, wordGlue).Find("xxx" + wordGlue + "yyy"); len(ms) != 0 {
		t.Fatal("a row with no count found a word glued inside another")
	}
}

// The hashes are written out, so Lines and Find cannot change together unseen: lists already made hold them.
func TestAHashWrittenOutHoldsLinesAndFind(t *testing.T) {
	t.Parallel()
	const (
		spaced = "57c343573aa8df1fa2f7b6704b279c9f50417af558bd5884329e30eafddcabcb" // brindle ostrava
		joined = "d81b2db8319cc740f14254969869268a5aab354501c8620bc3dd8acf460eb675" // brindleostrava
	)
	ls, err := Lines(wordTwo, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(ls, "\n"), spaced+"\n"+joined+" 14"; got != want {
		t.Errorf("Lines:\n%s\nwant:\n%s", got, want)
	}
	l, err := Read([]byte(spaced + "\n" + joined + " 14\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"see Brindle Ostrava now", "xbrindleostravay"} {
		if len(l.Find(text)) != 1 {
			t.Errorf("not found in %q", text)
		}
	}
}

func TestTextThatIsNotUTF8IsNotDecoded(t *testing.T) {
	t.Parallel()
	l := listOf(t, false, wordNon)
	if len(l.Find("by zo\u00eb kr\u00fcger")) != 1 {
		t.Fatal("the name in UTF-8 was not found")
	}
	// The same name in Latin-1: each accented letter is one byte, which is no UTF-8.
	if ms := l.Find("by zo\xeb kr\xfcger"); len(ms) != 0 {
		t.Fatalf("matches %v in a Latin-1 text", ms)
	}
}

func TestABadListIsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		data string
		line int // 0 for ErrEmpty
	}{
		"an empty list":       {"", 0},
		"only comments":       {"# nothing\n\n", 0},
		"a name in the clear": {wordOne + "\n", 1},
		"a short hash":        {"abcd\n", 1},
		"a bad count":         {hashOf("a") + " x\n", 1},
		"a negative count":    {hashOf("a") + " -3\n", 1},
		// A caller that hands over its own lines blank is told the file's line.
		"a bad line after blanked ones": {"\n\n# c\n" + hashOf("a") + "\n\n" + wordOne + "\n", 6},
	} {
		l, err := Read([]byte(c.data))
		if err == nil || l != nil {
			t.Errorf("%s: read", name)
			continue
		}
		var bad *LineError
		switch {
		case c.line == 0 && !errors.Is(err, ErrEmpty):
			t.Errorf("%s: not ErrEmpty: %v", name, err)
		case c.line != 0 && (!errors.As(err, &bad) || bad.Line != c.line):
			t.Errorf("%s: not line %d: %v", name, c.line, err)
		}
		if strings.Contains(err.Error(), wordOne) {
			t.Errorf("%s: the error holds the line", name)
		}
	}
	if _, err := Read([]byte("\xef\xbb\xbf" + hashOf("a") + " 1 one\n")); err != nil {
		t.Errorf("a list with a byte-order mark: %v", err)
	}
	if _, err := Lines("  ", false); err == nil {
		t.Error("a name of no word was hashed")
	}
	if _, err := Lines("a b c d e", false); err == nil {
		t.Error("a name of five words was hashed")
	}
}

func TestLenCountsTheLinesAndHasNoteKnowsTheirNotes(t *testing.T) {
	t.Parallel()
	row := hashOf(wordOne)
	l, err := Read([]byte("# c\n" + row + " 0 first note\n" + row + " 0 second\n\n" + hashOf("other") + " 0 elsewhere\n"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Len() != 3 {
		t.Errorf("Len %d, want 3", l.Len())
	}
	var unmade *List
	if unmade.Len() != 0 || (&List{}).Len() != 0 {
		t.Error("a List that Read did not make has a length")
	}
	ms := l.Find("see " + wordOne)
	if len(ms) != 1 || ms[0].Start != 4 || ms[0].End != 4+len(wordOne) {
		t.Fatalf("matches %v, want the one at the name", ms)
	}
	for note, want := range map[string]bool{"first note": true, "second": true, "first": false, "elsewhere": false, "": false} {
		if ms[0].HasNote(note) != want {
			t.Errorf("HasNote(%q) is not %t", note, want)
		}
	}
	if (Match{}).HasNote("first note") {
		t.Error("a Match of no list has a note")
	}
}

// Nothing of a list, of a text or of a hash is in what a value of the package prints: on its own, or in another
// struct's unexported field, where fmt calls no method of it.
//
// What it costs when this fails: a program that logs a value holding a List or a Match writes the hashes of the
// names, or the notes beside them, into its log.
func TestNoVerbPrintsWhatAValueHolds(t *testing.T) {
	t.Parallel()
	const note = "umbernote"
	text := "see " + wordOne + " here"
	sums, err := Lines(wordOne, true)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Read([]byte(sums[0] + " " + note + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	ms := l.Find(text)
	if len(ms) != 1 || !ms[0].HasNote(note) {
		t.Fatalf("matches %v, want one that has the note", ms)
	}
	_, lineErr := Read([]byte(wordOne + " " + note + "\n"))
	_, emptyErr := Read([]byte("# " + wordOne + "\n"))
	_, noWordErr := Lines(" - ", true)
	_, longErr := Lines(wordOne+" b c d e", true)
	var typed *LineError
	if !errors.As(lineErr, &typed) || emptyErr == nil || noWordErr == nil || longErr == nil {
		t.Fatal("an error of the test is missing")
	}

	secrets := []string{wordOne, note, sums[0][:16], strings.ToUpper(sums[0][:16])}
	for _, s := range []string{wordOne, note, sums[0][:16]} {
		secrets = append(secrets, fmt.Sprintf("%x", s), fmt.Sprintf("%X", s))
	}
	// A hash or the rows of a list, printed as fmt prints the map that holds them.
	secrets = append(secrets, "map[")

	// %z is a verb fmt has no use for.
	verbs := []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%z"}
	values := map[string]any{
		"a List":                        *l,
		"a *List":                       l,
		"a Match":                       ms[0],
		"matches":                       ms,
		"an unexported List":            struct{ l List }{*l},
		"an unexported *List":           struct{ l *List }{l},
		"an unexported Match":           struct{ m Match }{ms[0]},
		"an unexported []Match":         struct{ m []Match }{ms},
		"a struct of them, in a struct": struct{ in struct{ l *List } }{struct{ l *List }{l}},
		"a LineError":                   lineErr,
		"an empty list's error":         emptyErr,
		"the error of no word":          noWordErr,
		"the error of too many words":   longErr,
		"an unexported LineError":       struct{ e *LineError }{typed},
		"unexported errors":             struct{ a, b, c, d error }{lineErr, emptyErr, noWordErr, longErr},
	}
	for name, v := range values {
		for _, verb := range verbs {
			got := fmt.Sprintf(verb, v)
			for _, s := range secrets {
				if strings.Contains(got, s) {
					t.Errorf("%s under %s prints %q:\n%s", name, verb, s, got)
				}
			}
		}
	}
	for _, verb := range verbs {
		if got := fmt.Sprintf(verb, l); got != "namelist.List" {
			t.Errorf("a *List under %s: %q", verb, got)
		}
		if got, want := fmt.Sprintf(verb, ms[0]), fmt.Sprintf("{4 %d}", 4+len(wordOne)); got != want {
			t.Errorf("a Match under %s: %q, want %q", verb, got, want)
		}
	}

	// The check above sees the leak that one pointer leaves open, so it is not passing for want of looking.
	one := struct{ c *contents }{l.contents()}
	for _, verb := range []string{"%s", "%q"} {
		if got := fmt.Sprintf(verb, one); !strings.Contains(got, "map[") || !strings.Contains(got, note) {
			t.Errorf("under %s fmt prints a struct behind one pointer otherwise than the comment at List's field says:\n%s", verb, got)
		}
	}
}

// What it costs when this fails: a type that compares holds a pointer again, or nothing, and a diff printer that
// reads unexported fields may follow it to the hashes and notes.
func TestNeitherTypeIsComparable(t *testing.T) {
	t.Parallel()
	for _, typ := range []reflect.Type{reflect.TypeFor[List](), reflect.TypeFor[Match]()} {
		if typ.Comparable() {
			t.Errorf("%s is comparable", typ)
		}
	}
}

// What it costs when this fails: a program that scans from several goroutines with one List races.
func TestFindFromSeveralGoroutines(t *testing.T) {
	t.Parallel()
	l := listOf(t, true, wordOne, wordTwo, wordGlue)
	text := strings.Repeat("xx"+wordGlue+"yy and brindle ostrava, "+wordOne+"\n", 50)
	want := fmt.Sprint(l.Find(text))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				if got := fmt.Sprint(l.Find(text)); got != want {
					t.Error("Find gave another answer beside other calls")
				}
			}
		})
	}
	wg.Wait()
}

// What it costs when this fails: a List that was never read answers that a text holds no name.
func TestFindOnAListReadDidNotMakePanics(t *testing.T) {
	t.Parallel()
	var none *List
	for name, l := range map[string]*List{"nil": none, "zero": {}} {
		func() {
			defer func() {
				if got := recover(); got != "namelist: Find on a List that Read did not make" {
					t.Errorf("a %s List: recovered %v", name, got)
				}
			}()
			l.Find(wordOne)
		}()
	}
}
