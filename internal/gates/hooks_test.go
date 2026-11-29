package main

import (
	"os"
	"slices"
	"testing"
)

// hooks/ holds pre-commit and pre-push and nothing else: the two hooks hatch ships. A clone whose
// core.hooksPath names the tracked hooks/ runs the hooks of whatever tree it has checked out, so a branch
// that adds a post-checkout, a post-merge or any other hook there runs it on the machine of whoever checks
// it out, merges it or rebases onto it.
//
// What it costs when this fails: a pull request that adds a hook is red here, on CI, before anyone takes
// it into a clone. Without the check it is a review's eye alone that keeps the hook from running.
func TestHooksHoldsPreCommitAndPrePushAlone(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir("../../hooks")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	regular := true
	for _, e := range entries {
		names = append(names, e.Name())
		regular = regular && e.Type().IsRegular()
	}
	if !slices.Equal(names, []string{"pre-commit", "pre-push"}) || !regular {
		t.Errorf("hooks/ holds %q; it holds the files pre-commit and pre-push alone", names)
	}
}
