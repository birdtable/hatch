package leak

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dlclark/regexp2"
)

// The class with a lead finds what a search of the whole line finds: the same matches, at the same places. The lines are
// every string of up to 7 of a few characters that matter to the email class, each alone and after 7 and 9 letters,
// so that a try starts on each side of the 8 before an @.
//
// What it costs when this fails: a push lets an address out.
func TestAClassWithALeadFindsWhatItsPatternFinds(t *testing.T) {
	t.Parallel()
	cs := mustClasses(t)
	i := slices.IndexFunc(cs, func(c class) bool { return c.name == emailClass })
	if i < 0 || cs[i].lead == nil {
		t.Fatal("the email class has no lead")
	}
	led := cs[i]
	whole := led
	whole.lead = nil
	found := func(c *class, line []rune) string {
		var out []string
		if err := c.matches(line, func(m *regexp2.Match) error {
			out = append(out, fmt.Sprintf("%d+%d", m.Index, m.Length))
			return nil
		}); err != nil {
			t.Fatalf("%q: %v", string(line), err)
		}
		return strings.Join(out, " ")
	}
	matched := 0
	ends := []string{""}
	for range 7 {
		var next []string
		for _, e := range ends {
			for _, ch := range []string{"a", "@", ".", "é"} {
				next = append(next, e+ch)
			}
		}
		ends = next
		for _, e := range ends {
			for _, text := range []string{e, "aaaaaaa" + e, "aaaaaaaaa" + e, e + ".io", "a@" + e + ".io"} {
				line := []rune(text)
				want := found(&whole, line)
				if got := found(&led, line); got != want {
					t.Fatalf("%q: got %q, want %q", text, got, want)
				}
				if want != "" {
					matched++
				}
			}
		}
	}
	if matched < 1000 {
		t.Fatalf("%d lines held a match: the lines do not try the class", matched)
	}
}
