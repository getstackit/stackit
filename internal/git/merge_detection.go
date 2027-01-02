package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// MergeBranches merges one or many branches into the current branch.
// Git applies the requested fast-forward and merge-commit options.
func (r *runner) MergeBranches(ctx context.Context, branches []string, opts MergeOptions) error {
	if len(branches) == 0 {
		return nil
	}
	args := []string{"merge"}
	if opts.FFOnly {
		args = append(args, "--ff-only")
	}
	if opts.NoEdit {
		args = append(args, "--no-edit")
	}
	if opts.NoFF {
		args = append(args, "--no-ff")
	}
	if opts.Message != "" {
		args = append(args, "-m", opts.Message)
	}
	args = append(args, branches...)

	_, err := r.Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("failed to merge branches: %w", err)
	}
	return nil
}

func (r *runner) IsMergeInProgress(ctx context.Context) bool {
	gitDir := r.getGitDir(ctx)
	mergeHead := filepath.Join(gitDir, "MERGE_HEAD")
	if _, err := os.Stat(mergeHead); err == nil {
		return true
	}
	return false
}

func (r *runner) MergeAbort(ctx context.Context) error {
	_, err := r.Run(ctx, "merge", "--abort")
	if err != nil {
		return fmt.Errorf("merge abort failed: %w", err)
	}
	return nil
}

// GetUnmergedFiles lists the paths with unresolved conflicts. The list is
// NUL-separated (-z) so paths with spaces or non-ASCII characters come back
// verbatim instead of C-quoted. A failed read is returned, not reported as "no
// conflicts": callers use an empty result to decide a conflict is resolved.
func (r *runner) GetUnmergedFiles(ctx context.Context) ([]string, error) {
	output, err := r.RunRaw(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, fmt.Errorf("failed to list unmerged files: %w", err)
	}
	files := splitNulTerminated(output)
	if files == nil {
		return []string{}, nil
	}
	return files, nil
}

// IsMerged reports whether branchName's commits have landed in target using
// cheap Git history checks only: ancestry, and per-commit patch matching via
// `git cherry` (which covers plain merge commits and rebase merges, since both
// preserve each commit's patch-id). It deliberately does NOT detect squash
// merges — those collapse N commits into one new commit that matches no
// individual branch commit, and proving equivalence needs an aggregate patch-id
// scan over the target's recent history. That scan is too expensive to run on
// every IsMerged call (this is invoked in loops over every tracked branch), so
// callers that have a reason to suspect a squash merge opt into IsSquashMerged.
func (r *runner) IsMerged(ctx context.Context, branchName, target string) (bool, error) {
	// Get merge base
	mergeBase, err := r.GetMergeBase(ctx, branchName, target)
	if err != nil {
		return false, fmt.Errorf("failed to get merge base: %w", err)
	}

	// Get branch revision
	branchRev, err := r.ReadRevisions(ctx, branchName).One()
	if err != nil {
		return false, fmt.Errorf("failed to get branch revision: %w", err)
	}

	// If merge base equals branch revision, branch is already merged
	if mergeBase == branchRev {
		return true, nil
	}

	// Use git cherry to check if all commits are in trunk
	// git cherry <trunk> <branch> returns commits that are in branch but not in trunk
	// If empty, all commits are merged
	cherryOutput, err := r.Run(ctx, "cherry", target, branchName)
	if err != nil {
		// If cherry fails, fall back to simpler check
		// Check if branch tip is reachable from trunk
		return r.IsAncestor(ctx, branchRev, target)
	}

	// If cherry output is empty or all lines start with '-', branch is merged
	if cherryOutput == "" {
		return true, nil
	}

	// Check if all commits are marked as merged (lines starting with '-')
	lines := strings.SplitSeq(strings.TrimSpace(cherryOutput), "\n")
	for line := range lines {
		if line != "" && line[0] != '-' {
			return false, nil
		}
	}

	return true, nil
}

// SquashMergeCache memoizes immutable commit patch IDs for one higher-level
// operation. Create one at the operation boundary and pass it through repeated
// IsSquashMerged calls that scan the same target history.
type SquashMergeCache struct {
	commitPatchIDs sync.Map // map[string]string
}

// NewSquashMergeCache creates an operation-scoped cache for repeated
// IsSquashMerged checks against overlapping target history.
func NewSquashMergeCache() *SquashMergeCache {
	return &SquashMergeCache{}
}

// IsSquashMerged reports whether branchName was squash-merged into target by
// comparing the branch's aggregate diff patch-id against commits added to
// target since the branch diverged. Unlike IsMerged it does not short-circuit
// on ancestry or per-commit matches, so callers use it as a fallback once
// IsMerged returns false. It is comparatively expensive (a bounded log plus
// batches of target patches), so keep it out of broad IsMerged loops
// and call it only from explicit landing decisions.
func (r *runner) IsSquashMerged(ctx context.Context, branchName, target string, cache *SquashMergeCache) (bool, error) {
	mergeBase, err := r.GetMergeBase(ctx, branchName, target)
	if err != nil {
		return false, fmt.Errorf("failed to get merge base: %w", err)
	}
	branchRev, err := r.ReadRevisions(ctx, branchName).One()
	if err != nil {
		return false, fmt.Errorf("failed to get branch revision: %w", err)
	}
	return r.isSquashMerged(ctx, branchRev, mergeBase, target, cache)
}

// isSquashMerged detects whether branchName was squash-merged into target by
// comparing the aggregate branch diff's patch-id against commits reachable from
// target but not from mergeBase (i.e. commits added since the branch diverged).
// A squash merge creates a single commit whose diff matches the branch's
// combined diff even when unrelated target commits mean the full tree differs.
//
// Failure modes are biased toward the safe direction:
//
//   - False negative: if the target rewrote the same files between mergeBase and
//     the squash, or the squash landed further back than the scanned window, the
//     patch-ids differ and this returns false. Callers then rebase the branch and
//     surface any conflict in a throwaway validation worktree — no data loss.
//   - False positive: a match means some target commit has a byte-identical
//     combined diff (after --stable normalization), which means the branch's
//     changes already landed. Treating it as merged is correct in that case; an
//     accidental collision of unrelated changes is not realistic for patch-ids.
//
// The scan is bounded to keep long-lived trunks cheap; exceeding it only costs a
// false negative, never a wrong "merged".
func (r *runner) isSquashMerged(ctx context.Context, branchRev, mergeBase, target string, cache *SquashMergeCache) (bool, error) {
	branchPatchID, err := r.diffPatchID(ctx, RevRange{Base: mergeBase, Head: branchRev})
	if err != nil {
		return false, nil //nolint:nilerr
	}
	if branchPatchID == "" {
		return false, nil
	}

	// Enumerate commits on target since the merge-base (up to 200
	// commits to bound the scan on long-lived trunks).
	logOutput, err := r.Run(ctx, "log", "--format=%H", "-200", mergeBase+".."+target)
	if err != nil {
		return false, nil //nolint:nilerr
	}

	// Bound buffered patches and stop after the first matching batch.
	for batch := range slices.Chunk(strings.Fields(logOutput), 32) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		r.cachePatchIDs(ctx, batch, cache)
		for _, sha := range batch {
			// Empty patches produce no record. Resolve missing IDs individually
			// just as we do when either batch command fails.
			id, err := r.commitPatchID(ctx, sha, cache)
			if err == nil && id == branchPatchID {
				return true, nil
			}
		}
	}
	return false, nil
}

func (r *runner) cachePatchIDs(ctx context.Context, commits []string, cache *SquashMergeCache) {
	missing := make([]string, 0, len(commits))
	for _, sha := range commits {
		if _, ok := cache.commitPatchIDs.Load(sha); !ok {
			missing = append(missing, sha)
		}
	}
	if len(missing) < 2 {
		return
	}

	// The commit headers let patch-id associate each patch with its source
	// SHA even when show emits no diff for an empty or merge commit.
	patches, err := r.runStdinRaw(ctx, strings.Join(missing, "\n")+"\n",
		"show", "--no-walk=unsorted", "--format=commit %H", "--no-ext-diff", "--full-index", "--stdin")
	if err != nil {
		return
	}
	output, err := r.runStdin(ctx, patches, "patch-id", "--stable")
	if err != nil {
		return
	}
	ids := make(map[string]string, len(missing))
	for line := range strings.SplitSeq(output, "\n") {
		id, sha, ok := strings.Cut(line, " ")
		if !ok || !isHexSHA(id) || !slices.Contains(missing, sha) || ids[sha] != "" {
			return
		}
		ids[sha] = id
	}
	for sha, id := range ids {
		cache.commitPatchIDs.Store(sha, id)
	}
}

func (r *runner) diffPatchID(ctx context.Context, rr RevRange) (string, error) {
	base, head := rr.Base, rr.Head
	diffOutput, err := r.RunRaw(ctx, "diff", "--no-ext-diff", "--full-index", base, head)
	if err != nil {
		return "", err
	}
	return r.patchID(ctx, diffOutput)
}

func (r *runner) commitPatchID(ctx context.Context, commitSHA string, cache *SquashMergeCache) (string, error) {
	if cached, ok := cache.commitPatchIDs.Load(commitSHA); ok {
		return cached.(string), nil
	}

	diffOutput, err := r.RunRaw(ctx, "show", "--format=", "--no-ext-diff", "--full-index", commitSHA)
	if err != nil {
		return "", err
	}
	patchID, err := r.patchID(ctx, diffOutput)
	if err != nil {
		return "", err
	}
	cache.commitPatchIDs.Store(commitSHA, patchID)
	return patchID, nil
}

func (r *runner) patchID(ctx context.Context, diffOutput string) (string, error) {
	if strings.TrimSpace(diffOutput) == "" {
		return "", nil
	}
	output, err := r.runStdin(ctx, diffOutput, "patch-id", "--stable")
	if err != nil {
		return "", err
	}
	patchID, _, _ := strings.Cut(strings.TrimSpace(output), " ")
	return patchID, nil
}
