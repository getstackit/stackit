//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package session

import (
	"fmt"
	"os"
	"syscall"
)

// WithLock locks the Git admin directory itself. Closing the descriptor
// (including after an abrupt exit) releases the lock without a stale marker.
func WithLock(admin string, fn func() error) error {
	dir, err := os.Open(admin)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock worktree session: %w", err)
	}
	return fn()
}
