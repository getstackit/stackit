//go:build !(windows || linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package common

import (
	"errors"
	"os"
)

// Platforms without flock serialize reservations. Never expire a lock
// based on elapsed time alone.
func tryOwnershipLock(path string, _ bool) (func(), error) {
	dir := path + ".d"
	if err := os.Mkdir(dir, 0700); errors.Is(err, os.ErrExist) {
		return nil, errOwnershipBusy
	} else if err != nil {
		return nil, err
	}
	return func() { _ = os.Remove(dir) }, nil
}
