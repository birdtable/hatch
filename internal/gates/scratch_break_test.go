package main

import "testing"

// TestScratchBreak is on a scratch branch that never lands: it makes task release fail.
func TestScratchBreak(t *testing.T) {
	t.Fatal("scratch break: task release must be red at this commit")
}
