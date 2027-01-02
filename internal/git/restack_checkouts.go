package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// RestackCheckouts owns the pre-move checkout state for one sequential batch.
// Only InspectRestackCheckouts can bind it to a repository. Its zero value
// cannot publish a branch.
type RestackCheckouts struct {
	runner   Runner
	byBranch map[string]*restackCheckout
	blobs    map[string]string
	moves    RestackMoves
}

type restackCheckout struct {
	path            WorktreePath
	hold            string
	untracked       []string
	checkedRevision string
}

// InspectRestackCheckouts reads status before any ref moves. Afterwards the
// old checkout would look dirty even when it started out clean.
func InspectRestackCheckouts(ctx context.Context, r Runner) (RestackCheckouts, error) {
	list, err := r.ListWorktrees(ctx)
	if err != nil {
		return RestackCheckouts{}, fmt.Errorf("cannot restack without inspecting Git worktrees: %w", err)
	}
	checkouts := RestackCheckouts{runner: r, moves: make(RestackMoves), byBranch: make(map[string]*restackCheckout, len(list))}
	for _, wt := range list {
		if wt.Branch == "" {
			continue
		}
		if previous := checkouts.byBranch[wt.Branch]; previous != nil {
			previous.hold = fmt.Sprintf("branch is checked out in multiple worktrees including %s and %s", previous.path, wt.Path)
			continue
		}
		checkout := &restackCheckout{path: wt.Path}
		checkouts.byBranch[wt.Branch] = checkout
		if wt.Prunable || wt.Path == "" {
			checkout.hold = fmt.Sprintf("worktree %s %s", wt.Path, PrunableWorktreeReason)
			continue
		}
		tracked, err := r.WorktreeHasTrackedChanges(ctx, wt.Path)
		switch {
		case err != nil:
			checkout.hold = fmt.Sprintf("worktree %s could not be inspected: %v", wt.Path, err)
		case tracked:
			checkout.hold = fmt.Sprintf("worktree %s has uncommitted changes", wt.Path)
		default:
			checkout.untracked, err = r.GetUntrackedFilesIn(ctx, wt.Path)
			if err != nil {
				checkout.hold = fmt.Sprintf("untracked files in worktree %s could not be listed: %v", wt.Path, err)
			}
		}
	}
	return checkouts, nil
}

// HoldReason reports a previous refusal, including an incoming path collision.
func (c RestackCheckouts) HoldReason(name string) string {
	if checkout := c.byBranch[name]; checkout != nil {
		return checkout.hold
	}
	return ""
}

// HasUntracked indicates whether an ordinary replay needs to inspect its base.
func (c RestackCheckouts) HasUntracked(name string) bool {
	checkout := c.byBranch[name]
	return checkout != nil && len(checkout.untracked) != 0
}

// CheckIncoming remembers a refusal for descendants. A successful check
// applies only to this exact tree. A replay can produce a different tree
// from the base used by an earlier preflight check.
func (c RestackCheckouts) CheckIncoming(ctx context.Context, name, revision string) string {
	checkout := c.byBranch[name]
	if checkout == nil {
		return ""
	}
	if checkout.hold != "" || len(checkout.untracked) == 0 || (revision != "" && checkout.checkedRevision == revision) {
		return checkout.hold
	}
	var collides, known bool
	if revision != "" {
		collides, known = CheckoutCollision(ctx, c.runner, checkout.path, revision, checkout.untracked)
	}
	switch {
	case !known:
		checkout.hold = fmt.Sprintf("untracked files in worktree %s could not be checked against the incoming commit", checkout.path)
	case collides:
		checkout.hold = fmt.Sprintf("worktree %s has untracked files the incoming commit would overwrite", checkout.path)
	default:
		checkout.checkedRevision = revision
	}
	return checkout.hold
}

// PrepareMetadata batches immutable blob writes. A cache miss or a failed
// batch falls back to hashing the final value in Commit.
func (c *RestackCheckouts) PrepareMetadata(ctx context.Context, values []*Meta) {
	if c.runner == nil || len(values) < 2 {
		return
	}
	contents := make([]string, 0, len(values))
	for _, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			return
		}
		contents = append(contents, string(data))
	}
	shas, err := c.runner.CreateBlobs(ctx, contents...)
	if err != nil || len(shas) != len(contents) {
		return
	}
	c.blobs = make(map[string]string, len(contents))
	for i, content := range contents {
		c.blobs[content] = shas[i]
	}
}

// RestackMoves records the exact ref pairs published by a batch. Path is
// set only for a checkout whose index and files were also updated.
type RestackMoves map[string]RestackMove

type RestackMove struct {
	Before, After                 string
	MetadataBefore, MetadataAfter string
	Path                          WorktreePath
	// Held identifies a checkout whose index and files continue left alone.
	// Abort can reverse the refs without writing to this checkout.
	Held *HeldCheckout `json:",omitempty"`
}

type HeldCheckout struct {
	Path            WorktreePath
	Staged, Working string
}

// InspectHeldCheckout fingerprints tracked contents using a private index
// and object directory. No drafts are written into the repository.
func InspectHeldCheckout(ctx context.Context, path WorktreePath, branch, tip string) (*HeldCheckout, error) {
	c, err := NewWorktreeComparison(path.String())
	if err != nil {
		return nil, err
	}
	state, err := c.capture(ctx, path, "-u")
	if err := errors.Join(err, c.Close()); err != nil {
		return nil, err
	}
	if state.Branch != branch || state.Head != tip {
		return nil, fmt.Errorf("checkout at %s no longer holds the expected tip of %s", path, branch)
	}
	return &HeldCheckout{Path: path, Staged: state.Staged, Working: state.Working}, nil
}

// Moves returns completed moves for the interrupted command's continuation.
func (c RestackCheckouts) Moves() RestackMoves { return c.moves }

// RestackUpdate pairs a conditional branch move with its metadata blob.
// An empty PreviousMetadataSHA requires the metadata ref to be absent.
type RestackUpdate struct {
	Move                BranchRefUpdate
	PreviousMetadataSHA string
	Metadata            *Meta
	Reflog              string
	Guard               RefUpdate // optional verification of a ref retaining the old tip
}

// Commit derives the reset target from the inspection. Callers cannot supply
// another path or request a ref-only publication. Once the refs move we must
// finish the reset even if the caller is canceled.
func (c RestackCheckouts) Commit(ctx context.Context, store *MetadataStore, update RestackUpdate) error {
	move := update.Move
	name := move.Branch
	if c.runner == nil {
		return fmt.Errorf("cannot restack %s without inspecting Git worktrees", name)
	}
	if name == "" || move.ExpectedOld == "" || move.NewRevision == "" || update.Metadata == nil || store == nil {
		return fmt.Errorf("incomplete restack update for %s", name)
	}
	if reason := c.CheckIncoming(ctx, name, move.NewRevision); reason != "" {
		return fmt.Errorf("refusing to move %s: %s", name, reason)
	}
	data, err := json.Marshal(update.Metadata)
	if err != nil {
		return fmt.Errorf("failed to marshal metadata for %s: %w", name, err)
	}
	sha := c.blobs[string(data)]
	if sha == "" {
		sha, err = One(c.runner.CreateBlobs(ctx, string(data)))
		if err != nil {
			return fmt.Errorf("failed to prepare metadata blob for %s: %w", name, err)
		}
	}
	// A previous branch's replay or blob preparation may have taken a
	// long time. Recheck the holder against the actual incoming tree.
	checkout := c.byBranch[name]
	if checkout != nil {
		current, err := c.runner.GetWorktreeCurrentBranch(ctx, checkout.path)
		if err != nil {
			return fmt.Errorf("checking worktree %s before moving %s: %w", checkout.path, name, err)
		}
		if current != "" && current != name {
			return fmt.Errorf("cannot move %s: worktree %s switched to %s", name, checkout.path, current)
		}
		if current == "" {
			// Ordinary replay detaches the invoking checkout. Never apply a
			// two-tree update to a checkout that no longer holds this branch.
			checkout = nil
		} else if reason := c.runner.WorktreeResetBlocker(ctx, checkout.path, move.NewRevision); reason != "" {
			checkout.hold = fmt.Sprintf("worktree %s %s", checkout.path, reason)
			return &WorktreeHeldError{Branch: name, WorktreePath: checkout.path, Reason: reason}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	oldMeta := update.PreviousMetadataSHA
	refs := []RefUpdate{
		{RefName: BranchRefName(name), NewSHA: move.NewRevision, OldSHA: move.ExpectedOld},
		{RefName: MetadataRefName(name), NewSHA: sha, OldSHA: oldMeta, MustNotExist: oldMeta == ""},
	}
	if update.Guard.VerifyOnly {
		refs = append(refs, update.Guard)
	}
	if err := c.runner.UpdateRefs(ctx, refs, update.Reflog); err != nil {
		store.InvalidateMetadata(name)
		return fmt.Errorf("failed to update refs atomically for %s: %w", name, err)
	}
	store.RecordCommitted(MetadataTierShared, CommittedMetadata{Branch: name, SHA: sha, Meta: update.Metadata})
	record := RestackMove{Before: move.ExpectedOld, After: move.NewRevision, MetadataBefore: oldMeta, MetadataAfter: sha}
	if checkout != nil {
		if err := RefreshRestackCheckout(ctx, c.runner, checkout.path, move); err != nil {
			return err
		}
		record.Path = checkout.path
	}
	c.moves[name] = record
	return nil
}

// PublishBranchCheckout moves a previously inspected branch and refreshes
// its holder. Once the ref moves, cancellation must not strand its checkout.
func PublishBranchCheckout(ctx context.Context, r Runner, path WorktreePath, move BranchRefUpdate) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if err := r.UpdateBranchRefCAS(ctx, move); err != nil {
		return fmt.Errorf("failed to update local branch %s: %w", move.Branch, err)
	}
	if path == "" {
		return nil
	}
	return RefreshRestackCheckout(ctx, r, path, move)
}

// RefreshRestackCheckout updates the index and files after publication. A
// two-tree checkout carries unrelated edits forward and refuses to overwrite
// conflicting saves made even after the final inspection. Never hard-reset
// on failure: the new ref is visible, but the user still owns those files.
func RefreshRestackCheckout(ctx context.Context, r Runner, path WorktreePath, move BranchRefUpdate) error {
	head, err := r.Run(ctx, "-C", path.String(), "rev-parse", "--verify", "HEAD")
	if err == nil && head != move.NewRevision {
		return fmt.Errorf("updated %s but HEAD changed in worktree %s; inspect the index and files before staging", move.Branch, path)
	}
	if err == nil {
		// read-tree protects tracked edits but can overwrite ignored files
		// created during publication. The index still describes the old tree.
		if blocker := untrackedBlocker(ctx, r, path, move.NewRevision); blocker != "" {
			return fmt.Errorf("updated %s but could not refresh worktree %s: %s; inspect the index and files before staging", move.Branch, path, blocker)
		}
		_, err = r.Run(ctx, "-C", path.String(), "read-tree", "-u", "-m", move.ExpectedOld, move.NewRevision)
	}
	if err != nil {
		return fmt.Errorf("updated %s but could not refresh worktree %s; inspect the index and files before staging: %w", move.Branch, path, err)
	}
	return nil
}
