package commithead

import (
	"slices"
	"strings"
	"testing"
)

// Only a tree and parents written as git writes them, ahead of everything else, are left out of a commit's headers.
// Every other header is read, with its number among all of them and its continued lines joined.
//
// What it costs when this fails: hatch leak and hatch names leave a line of a pushed commit unread.
func TestOfLeavesOutOnlyTheLeadingTreeAndParents(t *testing.T) {
	t.Parallel()
	sha1, sha256 := strings.Repeat("0a", 20), strings.Repeat("0a", 32)
	tree, parent := "tree "+sha1, "parent "+sha1
	for _, c := range []struct {
		name  string
		lines []string
		want  []Header
	}{
		{"a tree and two parents", []string{tree, parent, parent, "author a"}, []Header{{"author", 4, "author a"}}},
		{"the longer ids", []string{"tree " + sha256, "parent " + sha256, "author a"}, []Header{{"author", 3, "author a"}}},
		{"a continued header", []string{tree, "gpgsig one", " two", "  three", "encoding x"}, []Header{
			{"gpgsig", 2, "gpgsig one\ntwo\n three"},
			{"encoding", 3, "encoding x"},
		}},
		{"a malformed tree", []string{"tree words", parent}, []Header{
			{"tree", 1, "tree words"},
			{"parent", 2, parent},
		}},
		{"a tree with words after its id", []string{tree + " words"}, []Header{{"tree", 1, tree + " words"}}},
		{"a tree with a continued line", []string{tree, " words"}, []Header{{"tree", 1, tree + "\nwords"}}},
		{"a malformed parent", []string{tree, "parent words", parent}, []Header{
			{"parent", 2, "parent words"},
			{"parent", 3, parent},
		}},
		{"a tree and a parent that come later", []string{tree, "author a", tree, parent}, []Header{
			{"author", 2, "author a"},
			{"tree", 3, tree},
			{"parent", 4, parent},
		}},
	} {
		obj := strings.Join(c.lines, "\n") + "\n\nthe message is no header\n"
		if got := Of([]byte(obj)); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %#v, want %#v", c.name, got, c.want)
		}
	}
}

// A header's name is printed only when it is short and holds nothing but letters, digits and hyphens.
//
// What it costs when this fails: a refusal prints whatever a pushed commit put where a name goes.
func TestPlain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		want bool
	}{
		{"mergetag", true},
		{"gpgsig-sha256", true},
		{strings.Repeat("a", 40), true},
		{strings.Repeat("a", 41), false},
		{"a\x1b[2J", false},
		{"a\r", false},
		{"", false},
	} {
		if got := Plain(c.name); got != c.want {
			t.Errorf("%q: got %v, want %v", c.name, got, c.want)
		}
	}
}
