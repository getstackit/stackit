//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package common

import (
	"errors"
	"syscall"
)

// Leave the inode in place. Replacing it could let two callers lock
// different files. Process exit releases either kind of reservation.
func tryOwnershipLock(path string, exclusive bool) (func(), error) {
	f, err := openOwnershipLock(path)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errOwnershipBusy
		}
		return nil, err
	}
	return func() {
		// A concurrent fork may still hold a copy until its exec.
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
