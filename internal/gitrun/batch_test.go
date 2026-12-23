package gitrun

import (
	"errors"
	"strings"
	"testing"
)

// A batch whose patch has a header for every path but one ends the read: that path is not taken as clean. Each shape
// of header counts for its own path and no other.
//
// What it costs when this fails: a file git answered nothing for passes unread.
func TestABatchWithAPathThatHasNoHeaderIsAnError(t *testing.T) {
	t.Parallel()
	answer := func(patch string) func([]string) ([]byte, error) {
		return func([]string) ([]byte, error) { return []byte(patch), nil }
	}
	whole := strings.Join([]string{
		"diff --git a/a b b/a b",
		"diff --git a/z b/x b/z b/x",
		`diff --git "a/\303\251" "b/\303\251"`,
		"diff --git a/d/x b/d",
		"rename from d/x",
		"rename to d",
		"",
	}, "\n")
	paths := []string{"a b", "z b/x", "é", "d"}
	if _, _, err := Batches(paths, answer(whole)); err != nil {
		t.Errorf("every path has its header: %v", err)
	}
	for _, missing := range []string{"x", "b", "c", "d/x"} {
		if _, _, err := Batches(append([]string{missing}, paths...), answer(whole)); !errors.Is(err, ErrNoHeader) {
			t.Errorf("%q has no header: %v", missing, err)
		}
	}
}
