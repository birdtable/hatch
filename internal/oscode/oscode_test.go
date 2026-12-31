package oscode

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestRunRunsTheHalfItIsNamed(t *testing.T) {
	t.Parallel()
	var got []string
	half := Half{Name: "words", Summary: "the words of a system", Run: func(_ context.Context, args []string, _, _ io.Writer) int {
		got = args
		return Red
	}}
	var out, errOut strings.Builder
	if code := Run(t.Context(), []string{"words", "--list", "l.tsv"}, &out, &errOut, half); code != Red || !slices.Equal(got, []string{"--list", "l.tsv"}) {
		t.Errorf("exit %d with %q", code, got)
	}
	for _, args := range [][]string{nil, {"-h"}, {"calls"}} {
		errOut.Reset()
		if code := Run(t.Context(), args, &out, &errOut, half); code != Usage || !strings.Contains(errOut.String(), "the words of a system") {
			t.Errorf("%q: exit %d, %q", args, code, errOut.String())
		}
	}
}
