package archive

import (
	"os"

	"golang.org/x/sys/windows"
)

// FlushFileBuffers requires write access, which os.Open on a directory
// doesn't provide. Publish the synced ZIP with a write-through move.
func publishArchive(tmp, dest string) error {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

// Keep the no-replace link inside os.Root. Flush the new link's metadata
// through a writable file handle before allowing removal of the archive.
func (c checkout) publishFile(f *os.File, tmp, dest string) error {
	if err := c.root.Link(tmp, dest); err != nil {
		return err
	}
	return f.Sync()
}
