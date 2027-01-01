package common

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/getstackit/stackit/internal/demo"
	"github.com/getstackit/stackit/internal/git"
)

// Take the lock before constructing the engine, so a delayed command cannot
// start with an ownership graph from before a transfer. Never wait here.
// A hook can itself invoke Stackit while its parent holds the lock.
func guardOwnership(command, cwd string) (func(), error) {
	var exclusive bool
	switch command {
	case "undo", "abort", "worktree-attach", "worktree-detach", "worktree-repair", "worktree-prune", "worktree-remove":
		exclusive = true
	case "create", "modify", "absorb", "fold", "squash", "split", "move", "reorder", "pluck", "delete", "track", "untrack", "pop", "rename", "worktree-create":
	default:
		return nil, nil
	}
	if demo.Enabled() {
		return nil, nil
	}
	dir := git.GetGitCommonDir(cwd)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil, nil // let context construction report a missing repository
	}
	release, err := tryOwnershipLock(filepath.Join(dir, "stackit-ownership.lock"), exclusive)
	if err != nil {
		return nil, fmt.Errorf("cannot reserve worktree ownership for %s: %w", command, err)
	}
	return release, nil
}
