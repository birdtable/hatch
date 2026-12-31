package fall

import (
	"strings"
	"testing"

	"github.com/birdtable/hatch/internal/gittest"
)

// The pin is read from one file on both sides, tools/hatch.mod before tools/go.mod, and only its move
// up, with no replace of hatch, lets a list take the line of a newer id.
func TestCheckReadsThePinFromOneFile(t *testing.T) {
	t.Parallel()
	const old, mid, up = pin + "v0.35.0\n", pin + "v0.36.0\n", pin + "v0.37.0\n"
	const goMod, hatchMod = "tools/go.mod", "tools/hatch.mod"
	const fork = "replace github.com/birdtable/hatch => github.com/example/hatch v0.1.0\n"
	const other = "replace github.com/example/a => github.com/example/b v0.1.0\n"
	const none = "module tools\n\ngo 1.27\n"
	for _, c := range []struct {
		name      string
		base, now map[string]string // "" at now removes the file
		opens     bool
		note      string
	}{
		{"go.mod up", map[string]string{goMod: old}, map[string]string{goMod: up}, true, ""},
		{"go.mod stays", map[string]string{goMod: old}, nil, false, "from tools/go.mod: v0.35.0 at the merge base, v0.35.0 now"},
		{"go.mod down", map[string]string{goMod: up}, map[string]string{goMod: mid}, false, "v0.37.0 at the merge base, v0.36.0 now"},
		{"hatch.mod up beside go.mod", map[string]string{hatchMod: old, goMod: old}, map[string]string{hatchMod: up}, true, ""},
		{"go.mod up beside hatch.mod", map[string]string{hatchMod: old, goMod: old}, map[string]string{goMod: up}, false, "from tools/hatch.mod: v0.35.0 at the merge base, v0.35.0 now"},
		{"hatch.mod with no hatch", map[string]string{hatchMod: none, goMod: old}, map[string]string{goMod: up}, false, "tools/hatch.mod: no pin (it requires no hatch)"},
		{"hatch.mod added", map[string]string{goMod: old}, map[string]string{hatchMod: up}, false, "no pin (the file is not there) at the merge base, v0.37.0 now"},
		{"hatch.mod removed", map[string]string{hatchMod: old, goMod: old}, map[string]string{hatchMod: "", goMod: up}, false, "v0.35.0 at the merge base, no pin (the file is not there) now"},
		{"go.mod added", map[string]string{}, map[string]string{goMod: up}, false, "no pin (the file is not there) at the merge base"},
		{"go.mod removed", map[string]string{goMod: old}, map[string]string{goMod: ""}, false, "no pin (the file is not there) now"},
		{"replace at the merge base", map[string]string{goMod: old + fork}, map[string]string{goMod: up}, false, "no pin (it replaces hatch) at the merge base"},
		{"replace now", map[string]string{goMod: old}, map[string]string{goMod: up + fork}, false, "no pin (it replaces hatch) now"},
		// A line only Parse refuses: the lax parse would read v0.37.0 past it.
		{"go.mod that cannot be read", map[string]string{goMod: old}, map[string]string{goMod: up + "nonsense here\n"}, false, "no pin (it cannot be read as a go.mod file) now"},
		{"replace of another module", map[string]string{goMod: old + other}, map[string]string{goMod: up + other}, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			gittest.Init(t, dir, "-b", "main")
			put(t, dir, "a.go", "package a\n")
			put(t, dir, "list.tsv", "a.go\tx\t1\twhy\n")
			for name, text := range c.base {
				put(t, dir, name, text)
			}
			commit(t, dir)
			git(t, dir, "switch", "-q", "-c", "work")
			for name, text := range c.now {
				if text == "" {
					git(t, dir, "rm", "-q", name)
					continue
				}
				put(t, dir, name, text)
			}
			// Two new lines, so that one note for them is told from a note a line.
			put(t, dir, "list.tsv", "a.go\tx\t1\twhy\na.go\ty\t1\twhy\na.go\tz\t1\twhy\n")
			got := check(t, Request{
				Dir: dir, File: "list.tsv", Base: "main",
				Found: map[Key]int{{"a.go", "x"}: 1, {"a.go", "y"}: 1, {"a.go", "z"}: 1},
				Since: func(string) string { return "v0.36.0" },
			})
			if c.opens {
				said(t, got.Problems)
				if len(got.Notes) != 0 {
					t.Errorf("notes %q, want none where nothing is refused", got.Notes)
				}
				return
			}
			said(t, got.Problems, "a.go y", "a.go z")
			if len(got.Notes) != 1 || !strings.Contains(got.Notes[0], c.note) {
				t.Errorf("notes %q, want one with %q", got.Notes, c.note)
			}
		})
	}
}
