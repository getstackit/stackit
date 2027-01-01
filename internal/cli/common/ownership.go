package common

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/getstackit/stackit/internal/demo"
	"github.com/getstackit/stackit/internal/git"
)

var errOwnershipBusy = errors.New("another Stackit command is active, retry when it finishes")

const (
	ownershipWait        = 60 * time.Second
	ownershipNoticeDelay = time.Second
	// Git and its hooks are children of the command holding the lock. A
	// nested Stackit can try for its own reservation but cannot wait for
	// an owner that is also waiting for it to exit.
	gitHookNoWaitEnv = "STACKIT_GIT_HOOK_NO_OWNERSHIP_WAIT"
)

// Take the lock before constructing the engine, so a delayed command cannot
// start with an ownership graph from before a transfer.
func guardOwnership(ctx context.Context, command, cwd string, onWait func()) (func(), error) {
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
	path := filepath.Join(dir, "stackit-ownership.lock")
	wait := ownershipWait
	if os.Getenv(gitHookNoWaitEnv) == "1" {
		wait = 0
	}
	release, err := waitForOwnership(ctx, path, exclusive, wait, onWait)
	if wait == 0 && errors.Is(err, errOwnershipBusy) {
		err = fmt.Errorf("%w (a nested Git hook cannot wait for its parent. Use a Stackit lifecycle hook for this command)", err)
	}
	if errors.Is(err, os.ErrPermission) {
		return nil, fmt.Errorf("cannot reserve worktree ownership for %s: %w (in a shared repository, ask the owner to match the lock file's permissions to %s)", command, err, filepath.Join(dir, "config"))
	}
	if err != nil {
		return nil, fmt.Errorf("cannot reserve worktree ownership for %s: %w", command, err)
	}
	return release, nil
}

func waitForOwnership(ctx context.Context, path string, exclusive bool, wait time.Duration, onWait func()) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	release, err := tryOwnershipLock(path, exclusive)
	if wait <= 0 || !errors.Is(err, errOwnershipBusy) {
		return release, err
	}

	start := time.Now()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, errOwnershipBusy
		case <-ticker.C:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			release, err := tryOwnershipLock(path, exclusive)
			if !errors.Is(err, errOwnershipBusy) {
				return release, err
			}
			if onWait != nil && time.Since(start) >= ownershipNoticeDelay {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				onWait()
				onWait = nil
			}
		}
	}
}

// Follow the shared repository's config file permissions on first use. Git
// sets group/other access there according to its shared repository settings.
// Existing lock files stay in place so callers always lock the same inode.
func openOwnershipLock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if !errors.Is(err, os.ErrNotExist) {
		return file, err
	}
	mode := os.FileMode(0o600)
	if info, statErr := os.Stat(filepath.Join(filepath.Dir(path), "config")); statErr == nil && info.Mode().Perm()&0o022 != 0 {
		mode |= info.Mode().Perm() & 0o066
	}
	file, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, mode)
	if errors.Is(err, os.ErrExist) {
		return os.OpenFile(path, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, err
	}
	// The process umask may be stricter than the repository permissions.
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
