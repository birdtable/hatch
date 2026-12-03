package hook

import (
	"context"
	"fmt"
	"strings"

	"github.com/birdtable/hatch/internal/gitrun"
)

// mergeable refuses sha when --merges-into is given and sha does not merge
// into its ref, naming the files that conflict. into holds the ref's commit
// once read, so the ref is read once a push. It is git's own answer, merge-tree
// --write-tree, which writes tree and blob objects into the clone and changes
// no ref, no index and no working file. A ref that names no commit, and a git
// that answers neither clean nor a conflict, are refusals too, never a pass.
func (h *hook) mergeable(ctx context.Context, sha string, into *string) error {
	if h.c.merges == "" {
		return nil
	}
	if *into == "" {
		id, err := h.git.Commit(ctx, h.top, h.c.merges)
		if err != nil {
			return fmt.Errorf("--merges-into %s names no commit here, so whether %s merges into it is unknown: fetch it, then push again", h.c.merges, h.short(ctx, sha))
		}
		*into = id
	}
	m, err := h.git.R.MergeTree(ctx, h.top, *into, sha)
	if err != nil {
		return fmt.Errorf("git could not check that %s merges into %s: %w", h.short(ctx, sha), h.c.merges, gitrun.Bare(err))
	}
	if m.Clean {
		return nil
	}
	if len(m.Conflicts) == 0 {
		return fmt.Errorf("%s does not merge into %s, and git named no file: merge %s in, then push again", h.short(ctx, sha), h.c.merges, h.c.merges)
	}
	return fmt.Errorf("%s does not merge into %s; these files conflict: %s: merge %s in, resolve them, then push again", h.short(ctx, sha), h.c.merges, strings.Join(m.Conflicts, ", "), h.c.merges)
}
