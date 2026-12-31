// Package archive parks a managed checkout without moving its refs or index.
// The caller holds the checkout's session lock throughout either operation.
package archive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// Bound decompression even if a local archive is corrupted.
const maxFileSize = 16 << 30

const Filename = "stackit-archive.zip"
const lockReason = "Stackit archive"

type Result struct {
	Path            string `json:"path"`
	Files           int    `json:"files"`
	OriginalBytes   int64  `json:"original_bytes"`
	CompressedBytes int64  `json:"compressed_bytes"`
}

type checkout struct {
	root   *os.Root
	dest   string
	runner git.Runner
}

// Park leaves Git's admin directory and ignored files alone. Lock the
// worktree against Git pruning while its private archive is the source of truth.
func Park(ctx context.Context, path git.WorktreePath, restore bool) (Result, error) {
	dir := path.String()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = root.Close() }()
	admin := git.GetGitDir(dir)
	c := checkout{root: root, dest: filepath.Join(admin, Filename), runner: git.NewRunnerWithPath(dir, nil)}
	if restore {
		return c.restore(ctx)
	}
	if _, err := os.Lstat(c.dest); !errors.Is(err, os.ErrNotExist) {
		return Result{}, errors.New("archive already exists or cannot be inspected")
	}
	if _, err := c.runner.Run(ctx, "worktree", "lock", "--reason", lockReason, dir); err != nil {
		return Result{}, err
	}
	result, err := c.pack(ctx)
	if err != nil {
		if _, statErr := os.Stat(c.dest); errors.Is(statErr, os.ErrNotExist) {
			_, unlockErr := c.runner.Run(context.WithoutCancel(ctx), "worktree", "unlock", dir)
			err = errors.Join(err, unlockErr)
		} else {
			err = fmt.Errorf("archive preserved at %s, run worktree restore before continuing: %w", c.dest, err)
		}
	}
	return result, err
}

// Git can refresh stat data while the checkout is parked. Pin the logical
// index (including modes and stages), not its incidental byte representation.
func (c checkout) identity(ctx context.Context) (string, error) {
	head, err := c.runner.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	ref, err := c.runner.Run(ctx, "symbolic-ref", "HEAD")
	if err != nil {
		return "", err
	}
	index, err := c.runner.RunRaw(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s %x", ref, head, sha256.Sum256([]byte(index))), nil
}

func (c checkout) pack(ctx context.Context) (Result, error) {
	id, err := c.identity(ctx)
	if err != nil {
		return Result{}, err
	}
	paths, err := c.runner.RunRaw(ctx, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return Result{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.dest), "pack-*")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	w := zip.NewWriter(tmp)
	err = w.SetComment(id)
	for name := range strings.SplitSeq(paths, "\x00") {
		if err != nil || name == "" {
			break
		}
		err = addFile(ctx, c.root, w, name)
	}
	if err = errors.Join(err, w.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return Result{}, err
	}
	z, err := zip.OpenReader(tmp.Name())
	if err != nil {
		return Result{}, err
	}
	res, err := c.verify(ctx, z, false)
	if err = errors.Join(err, z.Close()); err != nil {
		return Result{}, err
	}
	info, err := os.Stat(tmp.Name())
	if err != nil {
		return Result{}, err
	}
	res.CompressedBytes = info.Size()
	if err = os.Rename(tmp.Name(), c.dest); err != nil {
		return Result{}, err
	}
	if err = syncDir(filepath.Dir(c.dest)); err != nil {
		return Result{}, err
	}
	for _, file := range z.File {
		if err = ctx.Err(); err != nil {
			return res, err
		}
		if err = c.retire(file); err != nil {
			return res, err
		}
	}
	return res, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func addFile(ctx context.Context, root *os.Root, w *zip.Writer, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() > maxFileSize {
		return fmt.Errorf("file exceeds archive limit at %q", name)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported file type at %q", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	h.Name = name
	h.Method = zip.Deflate
	dst, err := w.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, f)
	return err
}

// verify reads every byte (including ZIP checksums) before any removal or
// restore. A previous interrupted restore may have recreated identical files.
func (c checkout) verify(ctx context.Context, z *zip.ReadCloser, restore bool) (Result, error) {
	res := Result{Path: c.dest, Files: len(z.File)}
	id, err := c.identity(ctx)
	if err != nil {
		return res, err
	}
	if z.Comment != id {
		return res, errors.New("branch or index changed since archive")
	}
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if !filepath.IsLocal(f.Name) || filepath.ToSlash(filepath.Clean(f.Name)) != f.Name || strings.EqualFold(strings.Split(f.Name, "/")[0], ".git") || !f.Mode().IsRegular() {
			return res, fmt.Errorf("invalid archive entry %q", f.Name)
		}
		src, err := f.Open()
		if err != nil {
			return res, err
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(src, maxFileSize+1))
		if err = errors.Join(err, src.Close()); err != nil {
			return res, err
		}
		if n > maxFileSize {
			return res, errors.New("archive entry exceeds size limit")
		}
		res.OriginalBytes += n
		f.Comment = fmt.Sprintf("%x", hash.Sum(nil))
		if err := c.match(f.Name, f); err != nil && (!restore || !errors.Is(err, os.ErrNotExist)) {
			return res, err
		}
	}
	return res, nil
}

func (c checkout) match(name string, f *zip.File) error {
	info, err := c.root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != f.Mode().Perm() {
		return fmt.Errorf("file type or permissions changed at %q", name)
	}
	src, err := c.root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	h := sha256.New()
	if _, err = io.Copy(h, src); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != f.Comment {
		return fmt.Errorf("refusing to overwrite changed file %q", name)
	}
	return nil
}

func Exists(path git.WorktreePath) bool {
	_, err := os.Lstat(filepath.Join(git.GetGitDir(path.String()), Filename))
	return err == nil
}
