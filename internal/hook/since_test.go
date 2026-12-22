package hook

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

// worktreeHatchSince is the tag whose notes first carry the setting: a release batched under another number moves
// the constant with it.
//
// What it costs when this fails: arm takes the setting for a release that has no check.
func TestWorktreeHatchSinceIsTheTagThatShipsTheSetting(t *testing.T) {
	t.Parallel()
	const mark = "--worktree-hatch <path>"
	files, err := filepath.Glob("../../.changes/v*.md")
	must(t, err)
	var with []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		must(t, err)
		if strings.Contains(string(b), mark) {
			with = append(with, strings.TrimSuffix(filepath.Base(f), ".md"))
		}
	}
	if len(with) == 0 {
		t.Fatalf("no version's notes hold %q: the setting ships in %s", mark, worktreeHatchSince)
	}
	slices.SortFunc(with, semver.Compare)
	if with[0] != worktreeHatchSince {
		t.Errorf("the notes of %s are the first with %q, and worktreeHatchSince is %s", with[0], mark, worktreeHatchSince)
	}
}
