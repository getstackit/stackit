package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/getstackit/stackit/internal/git"
)

// GetWorkingTreeStatus returns staged, unstaged, and untracked status in a
// single git status --porcelain call instead of three separate subprocesses.
func (e *engineImpl) GetWorkingTreeStatus(ctx context.Context) (git.WorktreeStatus, error) {
	return e.git.ReadWorktreeStatus(ctx)
}

// GetUntrackedFileHunks returns synthetic hunks for all untracked files.
// This allows new files to be included in hunk-based operations like split.
func (e *engineImpl) GetUntrackedFileHunks(ctx context.Context) ([]git.Hunk, error) {
	files, err := e.git.GetUntrackedFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get untracked files: %w", err)
	}

	hunks := make([]git.Hunk, 0, len(files))
	for _, file := range files {
		content, err := os.ReadFile(filepath.Join(e.git.RepoRoot(), file))
		if err != nil {
			return nil, fmt.Errorf("failed to read untracked file %s: %w", file, err)
		}
		hunks = append(hunks, git.GenerateNewFileHunk(file, content))
	}
	return hunks, nil
}

// isDiffEmpty checks if the diff between base and head is empty
func (e *engineImpl) isDiffEmpty(ctx context.Context, base, head string) (bool, error) {
	diff, err := e.git.ReadDiffs(ctx, git.DiffCheckOnly, git.RevRange{Base: base, Head: head}).One()
	return diff.Empty, err
}

// GetChangedFiles returns the list of files changed between base and head
func (e *engineImpl) GetChangedFiles(ctx context.Context, rr git.RevRange) ([]string, error) {
	diff, err := e.ReadChangedFiles(ctx, rr).One()
	return diff.Files, err
}

// ReadChangedFiles batches path comparisons and keeps per-range failures.
func (e *engineImpl) ReadChangedFiles(ctx context.Context, ranges ...git.RevRange) git.ReadResults[git.DiffSummary] {
	return e.git.ReadDiffs(ctx, git.DiffNames, ranges...)
}

// GetRemoteURL returns the remote URL
func (e *engineImpl) GetRemoteURL(ctx context.Context) (string, error) {
	return e.git.GetConfig(ctx, "remote.origin.url")
}

// GetCurrentRevision returns the current revision (HEAD)
func (e *engineImpl) GetCurrentRevision(ctx context.Context) (string, error) {
	return e.git.ReadRevisions(ctx, "HEAD").One()
}

// StashList returns the stash list
func (e *engineImpl) StashList(ctx context.Context) (string, error) {
	return e.git.ListStash(ctx)
}

// GetCommitSHA returns the SHA at a relative position (0 = HEAD, 1 = HEAD~1)
func (e *engineImpl) GetCommitSHA(ctx context.Context, branchName string, offset int) (string, error) {
	return e.git.ReadRevisions(ctx, fmt.Sprintf("%s~%d", branchName, offset)).One()
}

// ListMetadataRefs returns a map of branch name to metadata-ref SHA for every
// stackit metadata ref, including refs whose branches no longer exist.
func (e *engineImpl) ListMetadataRefs(ctx context.Context) (map[string]string, error) {
	return e.metadata.ListMetadata(ctx)
}

// ReadMetadataRaw reads a single branch's metadata directly from its ref,
// bypassing the engine's tracked-branch cache.
func (e *engineImpl) ReadMetadataRaw(ctx context.Context, branchName string) (*git.Meta, error) {
	return e.metadata.ReadMetadata(ctx, branchName).One()
}

// BatchReadMetadataRaw reads raw metadata for many branches in one pass,
// returning per-branch errors so callers can detect corrupted refs.
func (e *engineImpl) BatchReadMetadataRaw(ctx context.Context, branchNames []string) (MetaMap, map[string]error) {
	return e.metadata.ReadMetadata(ctx, branchNames...).Split()
}

// DeleteMetadataRefsBatch deletes many branches' metadata refs in a single
// atomic git call, without the transactional rebuild performed by
// DeleteMetadata. Intended for pruning refs whose branches no longer exist.
func (e *engineImpl) DeleteMetadataRefsBatch(ctx context.Context, branchNames []string) error {
	refNames := make([]string, len(branchNames))
	for i, branchName := range branchNames {
		refNames[i] = git.MetadataRefName(branchName)
	}
	return e.git.DeleteRefs(ctx, refNames...)
}
