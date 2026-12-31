package archive

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Move first, then recheck the exact file we would discard. An editor may
// have replaced it since verification. Never unlink a newly created path.
func (c checkout) retire(f *zip.File) error {
	tmp := filepath.Join(filepath.Dir(f.Name), ".stackit-park-"+rand.Text())
	if err := c.root.Rename(f.Name, tmp); err != nil {
		return err
	}
	if err := c.match(tmp, f); err != nil {
		if linkErr := c.root.Link(tmp, f.Name); linkErr != nil {
			return fmt.Errorf("changed file preserved at %q: %w", tmp, err)
		}
		return errors.Join(err, c.root.Remove(tmp))
	}
	return c.root.Remove(tmp)
}

// A crash after worktree unlock can leave a verified ZIP beside a
// completely restored checkout. Only release a lock owned by this archive.
func (c checkout) archiveLocked() (bool, error) {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(c.dest), "locked"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(data)) != lockReason {
		return false, errors.New("worktree lock changed since archive")
	}
	return true, nil
}

func (c checkout) restore(ctx context.Context) (Result, error) {
	if _, err := c.archiveLocked(); err != nil {
		return Result{}, err
	}
	z, err := zip.OpenReader(c.dest)
	if err != nil {
		return Result{}, err
	}
	res, err := c.verify(ctx, z, true)
	if err == nil {
		for _, f := range z.File {
			if err = ctx.Err(); err != nil {
				break
			}
			if err = c.unpack(f); err != nil {
				break
			}
		}
	}
	if err = errors.Join(err, z.Close()); err != nil {
		return res, err
	}
	info, err := os.Stat(c.dest)
	if err != nil {
		return res, err
	}
	res.CompressedBytes = info.Size()
	locked, err := c.archiveLocked()
	if err != nil {
		return res, err
	}
	if locked {
		if _, err = c.runner.Run(ctx, "worktree", "unlock", c.root.Name()); err != nil {
			return res, err
		}
	}
	if err = os.Remove(c.dest); err != nil {
		return res, err
	}
	return res, nil
}

func (c checkout) unpack(f *zip.File) error {
	if err := c.match(f.Name, f); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(f.Name)
	if err := c.root.MkdirAll(dir, 0700); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	name := filepath.Join(dir, ".stackit-restore-"+rand.Text())
	dst, err := c.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = c.root.Remove(name) }()
	_, err = io.Copy(dst, io.LimitReader(src, maxFileSize+1))
	if err = errors.Join(err, dst.Chmod(f.Mode().Perm()), dst.Sync(), dst.Close()); err != nil {
		return err
	}
	if err = c.match(name, f); err != nil {
		return err
	}
	if err = c.root.Link(name, f.Name); err != nil {
		return err
	}
	return syncDir(filepath.Join(c.root.Name(), dir))
}
