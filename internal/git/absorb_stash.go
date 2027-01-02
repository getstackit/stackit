package git

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// SaveAbsorbStash creates a normal three-parent stash without publishing it
// to refs/stash. A stash ordinal can change even between a final lookup and
// a drop, so cleanup must use a private ref and compare its object ID.
func (r *runner) SaveAbsorbStash(ctx context.Context, ref, message, exclude string) (string, error) {
	tracked, err := r.Run(ctx, "stash", "create")
	if err != nil {
		return "", err
	}
	if tracked == "" {
		return "", errors.New("no tracked changes to absorb")
	}
	// A staged deletion can leave an ignored file or directory in place
	// of a tracked path. The untracked capture excludes these, and restore
	// can remove them. Check its exact source before saving or cleaning.
	if err := r.checkAbsorbRestore(ctx, tracked); err != nil {
		return "", err
	}
	paths, err := r.untrackedPaths(ctx)
	if err != nil {
		return "", err
	}
	// Preserve the shell's open output file in place, including its inode.
	paths = slices.DeleteFunc(paths, func(p string) bool { return p == exclude })
	for _, path := range paths {
		if strings.HasSuffix(path, "/") {
			return "", fmt.Errorf("cannot stash nested repository %q", path)
		}
	}
	untracked, err := r.captureUntrackedPaths(ctx, "untracked files for absorb", paths)
	if err != nil {
		return "", err
	}
	sha, err := r.Run(ctx, "commit-tree", tracked+"^{tree}", "-p", tracked+"^1", "-p", tracked+"^2", "-p", untracked, "-m", message)
	if err != nil {
		return "", err
	}
	if err := r.UpdateRefs(ctx, []RefUpdate{{RefName: ref, NewSHA: sha, MustNotExist: true}}, "save absorb"); err != nil {
		return "", err
	}

	// Only clean the paths we captured. Newly created files, ignored files
	// and redirected output must survive the rewrite.
	for chunk := range slices.Chunk(paths, restorePathBatchSize) {
		args := append([]string{gitLiteralPathspecs, "clean", "-f", "--"}, chunk...)
		if _, err := r.Run(ctx, args...); err != nil {
			return "", fmt.Errorf("absorb changes retained at %s: %w", ref, err)
		}
	}
	if _, err := r.Run(ctx, "restore", "--source="+sha+"^1", "--staged", "--worktree", "--no-recurse-submodules", "--", "."); err != nil {
		return "", fmt.Errorf("absorb changes retained at %s: %w", ref, err)
	}
	return sha, nil
}

// Only a path in the original tree but absent from the saved index can
// displace an ignored path. Avoid walking build directories on ordinary edits.
func (r *runner) checkAbsorbRestore(ctx context.Context, tracked string) error {
	removed, err := diffHasChanges(r, ctx, "diff", "--quiet", "--no-renames", "--diff-filter=D", tracked+"^1", tracked+"^2", "--")
	if err != nil || !removed {
		return err
	}
	ignored, err := r.ListIgnoredFiles(ctx, WorktreePath(r.getRepoRoot()))
	if err != nil {
		return err
	}
	switch collides, known := r.TreeContainsAnyPath(ctx, tracked+"^1", ignored); {
	case !known:
		return errors.New("cannot check ignored paths before absorb")
	case collides:
		return errors.New("absorb would overwrite an ignored file while restoring the original tree. Move it aside or commit the staged deletion first")
	}
	return nil
}
