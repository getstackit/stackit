package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RebaseResult represents the result of a rebase operation
type RebaseResult int

const (
	// RebaseDone indicates the rebase was successful
	RebaseDone RebaseResult = iota
	// RebaseConflict indicates a conflict occurred during rebase
	RebaseConflict
)

// RebaseOutcome represents the result of a rebase operation, including any
// conflicts that git rerere resolved automatically.
type RebaseOutcome struct {
	Result              RebaseResult
	RerereResolvedCount int
}

// RebaseSpec names the three refs of a `git rebase --onto` invocation: the
// commits in OldBase..Branch are replayed onto Onto.
type RebaseSpec struct {
	// Branch is the branch whose commits are replayed.
	Branch string
	// Onto is the new base the commits land on.
	Onto string
	// OldBase is the exclusive lower bound of the replayed range.
	OldBase string
}

func (r *runner) Rebase(ctx context.Context, spec RebaseSpec) (RebaseOutcome, error) {
	branchName := spec.Branch
	oldRev, err := r.ReadRevisions(ctx, branchName).One()
	if err != nil {
		return RebaseOutcome{Result: RebaseConflict}, fmt.Errorf("failed to get revision before rebase: %w", err)
	}

	outcome, newRev, _, err := RebaseDetached(ctx, r, spec)
	if err != nil || outcome.Result == RebaseConflict {
		return outcome, err
	}
	if err := r.UpdateBranchRefCAS(ctx, BranchRefUpdate{Branch: branchName, NewRevision: newRev, ExpectedOld: oldRev}); err != nil {
		return RebaseOutcome{Result: RebaseConflict, RerereResolvedCount: outcome.RerereResolvedCount}, fmt.Errorf("failed to update branch ref %s: %w", branchName, err)
	}

	return outcome, nil
}

// RebaseDetached replays commits onto a detached HEAD. The caller owns
// publication of the resulting SHA and any checkout restoration. A conflict
// leaves the rebase in progress and returns the remaining unmerged paths.
func RebaseDetached(ctx context.Context, r Runner, spec RebaseSpec) (RebaseOutcome, string, []string, error) {
	outcome := RebaseOutcome{Result: RebaseDone}
	// ~0 detaches HEAD. Also disable automatic movement of any other refs
	// inside the replay range, including when enabled in the user's config.
	_, err := r.Run(ctx, "-c", "rebase.updateRefs=false", "rebase", "--onto", spec.Onto, spec.OldBase, spec.Branch+"~0")
	if err != nil {
		if !r.IsRebaseInProgress(ctx) {
			_, _ = r.Run(ctx, "rebase", "--abort")
			return RebaseOutcome{Result: RebaseConflict}, "", nil, err
		}
		var conflicts []string
		outcome, conflicts, err = AutoContinueRerereRebase(ctx, r, err)
		if err != nil || outcome.Result == RebaseConflict {
			return outcome, "", conflicts, err
		}
	}

	sha, err := r.ReadRevisions(ctx, "HEAD").One()
	if err != nil {
		outcome.Result = RebaseConflict
		return outcome, "", nil, fmt.Errorf("failed to get revision after rebase: %w", err)
	}
	return outcome, sha, nil, nil
}

func (r *runner) rebaseContinueOnce(ctx context.Context) error {
	_, err := r.RunWithEnv(ctx, []string{gitEditorTrue}, "rebase", "--continue")
	return err
}

// MaxRerereContinueIterations caps the auto-continue loop so a pathological
// rebase cannot spin forever. Real rebases finish in far fewer iterations.
const MaxRerereContinueIterations = 1000

// AutoContinueRerereRebase drives `git rebase --continue` while rerere keeps
// all conflicts resolved (no unmerged files remain). It returns:
//   - RebaseOutcome with Result=RebaseDone and the count of rerere-resolved
//     commits when the rebase completes.
//   - RebaseOutcome with Result=RebaseConflict and the list of unmerged files
//     when rerere cannot resolve a conflict.
//   - a non-nil error if `rebase --continue` fails unexpectedly or the
//     iteration cap is hit. The originalErr is wrapped into these errors so
//     callers keep the context that triggered auto-continue.
func AutoContinueRerereRebase(ctx context.Context, r Runner, originalErr error) (RebaseOutcome, []string, error) {
	outcome := RebaseOutcome{Result: RebaseConflict}
	skipNextContinueCount := false

	for range MaxRerereContinueIterations {
		if !r.IsRebaseInProgress(ctx) {
			outcome.Result = RebaseDone
			return outcome, nil, nil
		}

		unmergedFiles, err := applyRerereToUnmerged(ctx, r)
		if err != nil {
			return outcome, nil, fmt.Errorf("failed to read unmerged files during rerere auto-continue: %s (rebase error: %w)", err.Error(), originalErr)
		}
		if len(unmergedFiles) > 0 {
			return outcome, unmergedFiles, nil
		}

		if _, err := r.RunWithEnv(ctx, []string{gitEditorTrue}, "rebase", "--continue"); err != nil {
			if isRebaseContinueStagedChangesError(err) && r.IsRebaseInProgress(ctx) {
				unmergedFiles, filesErr := r.GetUnmergedFiles(ctx)
				if filesErr == nil && len(unmergedFiles) == 0 {
					if _, commitErr := r.RunWithEnv(ctx, []string{gitEditorTrue}, "commit"); commitErr != nil {
						return outcome, nil, fmt.Errorf("commit after rerere replay failed: %w", commitErr)
					}
					outcome.RerereResolvedCount++
					skipNextContinueCount = true
					continue
				}
			}
			if r.IsRebaseInProgress(ctx) {
				// rerere.autoupdate may not have staged the replayed
				// resolution by the time `rebase --continue` returns, so give
				// rerere the same explicit chance to apply (and, with
				// autoupdate, stage) a known resolution as the top of the loop
				// before treating this as an unresolved conflict.
				unmergedFiles, filesErr := applyRerereToUnmerged(ctx, r)
				if filesErr == nil {
					if len(unmergedFiles) > 0 {
						return outcome, unmergedFiles, nil
					}
					outcome.RerereResolvedCount++
					continue
				}
			}
			return outcome, nil, fmt.Errorf("rebase --continue failed after rerere replay: %w", err)
		}
		if skipNextContinueCount {
			skipNextContinueCount = false
		} else {
			outcome.RerereResolvedCount++
		}
	}

	return outcome, nil, fmt.Errorf("rerere auto-continue exceeded %d iterations: %w", MaxRerereContinueIterations, originalErr)
}

// applyRerereToUnmerged replays any recorded rerere resolutions for the
// currently-conflicted paths (staging them when rerere.autoupdate is on) and
// returns the paths that remain unmerged afterwards. It is a no-op when nothing
// is unmerged. Callers use the returned slice to decide whether a conflict is
// genuinely unresolved: a non-empty result means rerere had no resolution to
// apply (or one that did not fully clear the conflict).
func applyRerereToUnmerged(ctx context.Context, r Runner) ([]string, error) {
	unmerged, err := r.GetUnmergedFiles(ctx)
	if err != nil {
		return nil, err
	}
	if len(unmerged) == 0 {
		return unmerged, nil
	}
	// A failed `git rerere` simply means no resolution was applied; keep the
	// current unmerged set so the caller treats it as a genuine conflict.
	if _, rerereErr := r.Run(ctx, "rerere"); rerereErr == nil {
		refreshed, refreshErr := r.GetUnmergedFiles(ctx)
		if refreshErr != nil {
			return nil, refreshErr
		}
		unmerged = refreshed
	}
	return unmerged, nil
}

func isRebaseContinueStagedChangesError(err error) bool {
	if commandErr, ok := errors.AsType[*CommandError](err); ok {
		return strings.Contains(commandErr.Stderr, "you have staged changes in your working tree")
	}
	return strings.Contains(err.Error(), "you have staged changes in your working tree")
}

func (r *runner) continueRerereResolvedRebase(ctx context.Context, originalErr error) (RebaseOutcome, error) {
	outcome, _, err := AutoContinueRerereRebase(ctx, r, originalErr)
	return outcome, err
}

func (r *runner) RebaseContinueNoEdit(ctx context.Context) (RebaseOutcome, error) {
	err := r.rebaseContinueOnce(ctx)
	if err != nil {
		if r.IsRebaseInProgress(ctx) {
			return r.continueRerereResolvedRebase(ctx, err)
		}
		return RebaseOutcome{Result: RebaseConflict}, err
	}
	if r.IsRebaseInProgress(ctx) {
		return r.continueRerereResolvedRebase(ctx, nil)
	}
	return RebaseOutcome{Result: RebaseDone}, nil
}

func (r *runner) RebaseContinue(ctx context.Context) (RebaseOutcome, error) {
	err := r.rebaseContinueOnce(ctx)
	if err != nil {
		if r.IsRebaseInProgress(ctx) {
			return r.continueRerereResolvedRebase(ctx, err)
		}
		return RebaseOutcome{Result: RebaseConflict}, fmt.Errorf("rebase continue failed: %w", err)
	}
	if r.IsRebaseInProgress(ctx) {
		return r.continueRerereResolvedRebase(ctx, nil)
	}

	return RebaseOutcome{Result: RebaseDone}, nil
}

func (r *runner) RebaseAbort(ctx context.Context) error {
	_, err := r.Run(ctx, "rebase", "--abort")
	if err != nil {
		return fmt.Errorf("rebase abort failed: %w", err)
	}
	return nil
}

func (r *runner) InteractiveRebase(ctx context.Context, onto string) error {
	return r.RunInteractive(ctx, "rebase", "-i", onto)
}

func (r *runner) GetRebaseHead(ctx context.Context) (string, error) {
	// Try standard rebase head refs in order:
	// 1. REBASE_HEAD (standard)
	// 2. refs/rebase-merge/head (interactive)
	// 3. refs/rebase-apply/head (non-interactive)
	refs := []string{
		"REBASE_HEAD",
		"refs/rebase-merge/head",
		"refs/rebase-apply/head",
	}

	for _, refName := range refs {
		output, err := r.ReadRevisions(ctx, refName).One()
		if err == nil && output != "" {
			return strings.TrimSpace(output), nil
		}
	}

	return "", errors.New("rebase head not found")
}

func (r *runner) IsRebaseInProgress(ctx context.Context) bool {
	gitDir := r.getGitDir(ctx)
	if _, err := os.Stat(filepath.Join(gitDir, "rebase-merge")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(gitDir, "rebase-apply")); err == nil {
		return true
	}
	return false
}

// ReflogReader reads the history of the current checkout.
type ReflogReader interface {
	GetReflog(ctx context.Context, count int, format string) (string, error)
}

// ReplayedHEAD reports whether Git's sequencer accounts for every commit
// between the conflict checkpoint and the detached tip.
// Start at the current HEAD and walk back to the checkpoint. Require each
// replayed commit's parent to match the previous reflog entry, so a missing
// reflog entry cannot hide an ordinary commit. Missing or unfamiliar entries
// cause refusal. A finished detached rebase may have no finish entry.
func ReplayedHEAD(ctx context.Context, reader ReflogReader, revision, checkpoint string) bool {
	if checkpoint == "" {
		return false
	}
	if revision == checkpoint {
		return true
	}
	log, err := reader.GetReflog(ctx, -1, "%H%x09%P%x09%gs")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(log, "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 || fields[0] != revision {
			return false
		}
		if revision == checkpoint {
			return true
		}
		action, _, ok := strings.Cut(fields[2], ":")
		if !ok || (action != "rebase (continue)" && action != "rebase (pick)") {
			return false
		}
		revision = fields[1]
	}
	return false
}

// MatchesDetachedRebase reports whether Git is replaying the recorded tip
// onto the recorded base without a branch of its own to update.
func MatchesDetachedRebase(repoRoot, original, onto string) bool {
	if original == "" || onto == "" {
		return false
	}
	gitDir := GetGitDir(repoRoot)
	for _, backend := range []string{"rebase-merge", "rebase-apply"} {
		dir := filepath.Join(gitDir, backend)
		headName, _ := os.ReadFile(filepath.Join(dir, "head-name"))
		origHead, _ := os.ReadFile(filepath.Join(dir, "orig-head"))
		base, _ := os.ReadFile(filepath.Join(dir, "onto"))
		if strings.TrimSpace(string(headName)) == "detached HEAD" &&
			strings.TrimSpace(string(origHead)) == original && strings.TrimSpace(string(base)) == onto {
			return true
		}
	}
	return false
}

func (r *runner) CheckRebaseInProgress(ctx context.Context) error {
	if r.IsRebaseInProgress(ctx) {
		return errors.New("a rebase is already in progress. Please finish or abort it first")
	}
	return nil
}
