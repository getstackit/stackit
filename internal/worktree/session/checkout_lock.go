package session

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/getstackit/stackit/internal/git"
)

// WithCheckoutLock serializes ownership changes and removal. A claim can
// wait on an open descriptor while Git removes the whole admin directory.
// Never follow a missing checkout up to an enclosing repository's .git.
func WithCheckoutLock(path git.WorktreePath, fn func() error) error {
	marker := filepath.Join(path.String(), ".git")
	before, err := os.Lstat(marker)
	if err != nil {
		return err
	}
	admin := git.GetGitDir(path.String())
	return WithLock(admin, func() error {
		after, err := os.Lstat(marker)
		if err != nil {
			return err
		}
		if !os.SameFile(before, after) || git.GetGitDir(path.String()) != admin {
			return errors.New("worktree changed while waiting for session lock")
		}
		return fn()
	})
}
