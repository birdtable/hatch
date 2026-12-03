package names

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/birdtable/hatch/internal/gitrun"
)

// past holds the log it read to git's own count of the commits: a log with one
// more commit than rev-list counts is an error, and the same repository read
// by the real git is not.
//
// What it costs when this fails: a log that holds more or fewer commits than
// the history git counts is scanned, and the commits it left out go unread.
func TestPastHoldsTheLogToGitsOwnCount(t *testing.T) {
	dir := repo(t)
	write(t, dir, "b.txt", "second\n")
	commitAll(t, dir, "second")
	g, err := gitrun.Open(time.Minute, 1<<20)
	if err != nil {
		t.Skip("git is not on PATH")
	}
	if _, _, err := (scanner{git: g}).past(context.Background(), dir, "HEAD~1"); err != nil {
		t.Fatalf("the real git: %v", err)
	}
	// go-gitrun runs the log now, so a log with a record git never wrote
	// cannot be put in front of past; the check itself is held directly.
	for _, row := range []struct{ got, n int }{{2, 1}, {0, 1}} {
		err := sameCount(row.got, row.n)
		if err == nil || !strings.Contains(err.Error(), "rev-list counts") {
			t.Errorf("a log of %d commits against a count of %d gave %v", row.got, row.n, err)
		}
	}
	if err := sameCount(1, 1); err != nil {
		t.Errorf("a log that matches the count gave %v", err)
	}
}
