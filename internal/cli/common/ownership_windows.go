package common

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Reserve byte zero even when the file is empty. Like flock, the kernel
// releases a range lock when the process exits without running defers.
func tryOwnershipLock(path string, exclusive bool) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	handle := windows.Handle(f.Fd())
	var offset windows.Overlapped
	if err := windows.LockFileEx(handle, flags, 0, 1, 0, &offset); err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errors.New("another Stackit command is active, retry when it finishes")
		}
		return nil, err
	}
	return func() {
		_ = windows.UnlockFileEx(handle, 0, 1, 0, &offset)
		_ = f.Close()
	}, nil
}
