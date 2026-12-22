package main

import (
	"slices"
	"testing"
)

// A busy figure goes to --busy-before, a load average to --load-before, and no text to neither.
//
// What it costs when this fails: a tier over its budget on a busy machine is refused, or a figure hatch budget
// cannot read makes every held tier a usage error.
func TestTheLoadOfATierGoesToTheFlagOfItsKind(t *testing.T) {
	t.Parallel()
	bare := budgetArgs("row", "id", "pre-push", "1", "")
	if slices.Contains(bare, "--load-before") || slices.Contains(bare, "--busy-before") {
		t.Errorf("no load: %q", bare)
	}
	for load, flag := range map[string]string{"7.6/8": "--busy-before", "12.50": "--load-before"} {
		want := append(slices.Clone(bare), flag, load)
		if got := budgetArgs("row", "id", "pre-push", "1", load); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", load, got, want)
		}
	}
}
