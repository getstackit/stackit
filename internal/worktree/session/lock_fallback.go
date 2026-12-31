//go:build !(linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package session

import (
	"fmt"
	"os"
	"path/filepath"
)

// WithLock serializes ownership changes in the shared worktree admin directory.
// A stale lock needs inspection. Elapsed time never authorizes a takeover.
func WithLock(admin string, fn func() error) error {
	lock := filepath.Join(admin, "stackit-session.lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		return fmt.Errorf("session busy: %w", err)
	}
	defer func() { _ = os.Remove(lock) }()
	return fn()
}
