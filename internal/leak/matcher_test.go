package leak

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The matcher finds the hits scan finds, line by line, class by class, with the same count, for plain and regular
// expression names, a name that repeats, names that overlap, a back reference, a case another case folds to, and
// the CRLF end of a line.
//
// What it costs when this fails: the exempt read passes a hit scan refuses, or refuses a clean file.
func TestTheMatcherFindsWhatScanFinds(t *testing.T) {
	t.Parallel()
	const at = "@"
	patterns, err := loadClasses(patternsJSON)
	if err != nil {
		t.Fatal(err)
	}
	names, err := parseNames(strings.Join([]string{
		"zorkmid", "Zork", "aa", "ab", "bab", "kelvin-k", "o'brien", `thing\d+`, `(\w)\1x`, "a.c", "[xy]z", "plain name",
	}, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join([]string{
		"nothing here",
		"see " + decision + " and " + decision,
		"by ZORKMID and zorkmid and Zork",
		"aaaa abab bab",
		"K is the Kelvin sign: kelvin-K",
		"O'Brien thing12 thing7",
		"zzx abx a-c a.c xz yz",
		"mail me at someone" + at + "example.com or x" + at + "y.org",
		"Plain Name, plain name",
		"crlf line " + decision + "\r",
		"/home/someone/work /Us" + "ers/Bob/x C:\\Us" + "ers\\Al\\f /US" + "ERS/Zed/q",
		"BSD-3-Clause and GPL-2 and P" + "D-355 and D" + "L-12",
		"claude.ai/code/" + "session_ and " + "sess" + "ion_abcdefghijklmnop0123",
		"see platform-h" + "ub and console" + "-lead and files" + "-3 and x-pri" + "vate#12 and github.com/o/r-pri" + "vate",
		"mail noreply" + at + "github.com a" + at + "users.noreply.github.com b" + at + "sub.example.org c" + at + "v1.2.3",
		"session " + strings.Repeat("0", 8),
		"",
	}, "\n")
	for name, c := range map[string]struct {
		lists [][]class
		lit   []bool
	}{
		"patterns": {[][]class{patterns}, []bool{false}},
		"names":    {[][]class{names}, []bool{true}},
		"both":     {[][]class{patterns, names}, []bool{false, true}},
	} {
		var ms []*matcher
		for i, cs := range c.lists {
			m, err := newMatcher(cs, c.lit[i])
			if err != nil {
				t.Fatal(err)
			}
			ms = append(ms, m)
		}
		got, err := scanPiece(context.Background(), ms, text)
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for i, cs := range c.lists {
			want, err := scan(cs, text)
			if err != nil {
				t.Fatal(err)
			}
			total += len(want)
			if len(got[i]) != len(want) {
				t.Errorf("%s list %d: %d hits, scan finds %d", name, i, len(got[i]), len(want))
				continue
			}
			for j := range want {
				if got[i][j] != want[j] {
					t.Errorf("%s list %d hit %d: %+v, scan finds %+v", name, i, j, got[i][j], want[j])
				}
			}
		}
		if total == 0 {
			t.Errorf("%s: scan finds nothing in the text, so nothing is compared", name)
		}
	}
}

// A scan past its context's deadline is an error, not a pass, and so is one begun past it.
//
// What it costs when this fails: a read the hook's deadline should stop runs on, or ends clean with lines unread.
func TestAScanPastItsDeadlineIsAnError(t *testing.T) {
	t.Parallel()
	patterns, err := loadClasses(patternsJSON)
	if err != nil {
		t.Fatal(err)
	}
	m, err := newMatcher(patterns, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if _, err := scanPiece(ctx, []*matcher{m}, strings.Repeat("fine line\n", 5000)); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("a scan past its deadline is %v", err)
	}
}
