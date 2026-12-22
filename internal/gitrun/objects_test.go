package gitrun

import (
	"strings"
	"testing"
)

// An answer of cat-file --batch that is not every object asked for, each of the type asked for, is an error.
//
// What it costs when this fails: a commit or a tag goes unread and the run says nothing of it.
func TestAShortBatchAnswerIsAnError(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("a", 40)
	if got, err := batched([]byte(id+" commit 3\nabc\n"), "commit", []string{id}); err != nil || string(got[0]) != "abc" {
		t.Fatalf("a whole answer: %v %q", err, got)
	}
	for _, out := range []string{"", id + " missing\n", id + " commit 9\nabc\n", id + " blob 3\nabc\n", id + " commit 3\nabc\nmore\n"} {
		if _, err := batched([]byte(out), "commit", []string{id}); err == nil {
			t.Errorf("%q: no error", out)
		}
	}
}
