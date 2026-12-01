package secrets

import (
	"context"

	"github.com/birdtable/hatch/internal/gitrun"
)

// EmptyTree is the id of the empty tree in the object format of the repository at top, under the rules of this
// package's own use of it: git 2.42 or later.
func EmptyTree(ctx context.Context, g gitrun.Git, top string) (string, error) {
	return attrTree(ctx, g, top)
}
