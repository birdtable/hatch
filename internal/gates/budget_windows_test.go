package main

import (
	"strconv"
	"strings"
	"testing"
)

// On Windows, which keeps no load average, currentLoad is the busy CPUs as busy/CPUs, the text --busy-before takes.
//
// What it costs when this fails: a tier over its budget on a busy Windows machine is refused as the code's.
func TestTheCurrentLoadOnWindowsIsATextBusyBeforeTakes(t *testing.T) {
	t.Parallel()
	got := currentLoad(t.Context())
	busy, cpus, _ := strings.Cut(got, "/")
	b, errB := strconv.ParseFloat(busy, 64)
	n, errN := strconv.Atoi(cpus)
	if errB != nil || errN != nil || n < 1 || b < 0 || b > float64(n) {
		t.Errorf("currentLoad is %q, want busy/CPUs", got)
	}
}
