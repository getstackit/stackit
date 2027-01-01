//go:build !windows

package archive

import (
	"errors"
	"os"
	"path/filepath"
)

func publishArchive(tmp, dest string) error {
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dest))
}

func (c checkout) publishFile(_ *os.File, tmp, dest string) error {
	if err := c.root.Link(tmp, dest); err != nil {
		return err
	}
	return syncDir(filepath.Join(c.root.Name(), filepath.Dir(dest)))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
