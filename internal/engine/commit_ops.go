package engine

import (
	"context"

	"github.com/getstackit/stackit/internal/git"
)

// Commit creates a new commit with the given options.
func (e *engineImpl) Commit(ctx context.Context, opts git.CommitOptions) error {
	return e.git.CommitWithOptions(ctx, opts)
}
