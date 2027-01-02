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
