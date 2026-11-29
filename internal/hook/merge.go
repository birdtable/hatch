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
		out, err := h.out(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", h.c.merges+"^{commit}")
		if err != nil {
			return fmt.Errorf("--merges-into %s names no commit here, so whether %s merges into it is unknown: fetch it, then push again", h.c.merges, h.short(ctx, sha))
		}
		*into = strings.TrimSpace(out)
	}
	res, err := h.git.Run(ctx, h.top, "merge-tree", "--write-tree", "--name-only", "--no-messages", *into, sha)
	switch {
	case err != nil:
		return fmt.Errorf("git could not check that %s merges into %s: %w", h.short(ctx, sha), h.c.merges, gitrun.Bare(err))
	case res.Code == 0:
		return nil
	case res.Code == 1:
		files := conflictFiles(string(res.Stdout))
		if len(files) == 0 {
			return fmt.Errorf("%s does not merge into %s, and git named no file: merge %s in, then push again", h.short(ctx, sha), h.c.merges, h.c.merges)
		}
		return fmt.Errorf("%s does not merge into %s; these files conflict: %s: merge %s in, resolve them, then push again", h.short(ctx, sha), h.c.merges, strings.Join(files, ", "), h.c.merges)
	}
	return fmt.Errorf("git could not check that %s merges into %s: git merge-tree exited %d: %s", h.short(ctx, sha), h.c.merges, res.Code, strings.TrimSpace(string(res.Stderr)))
}

// conflictFiles are the paths git merge-tree --name-only prints after the tree
// it wrote on its first line, up to the blank line that ends them, each once.
func conflictFiles(out string) []string {
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	var files []string
	for _, l := range lines[min(1, len(lines)):] {
		if l == "" {
			break
		}
		if len(files) == 0 || files[len(files)-1] != l {
			files = append(files, l)
		}
	}
	return files
}
