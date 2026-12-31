package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/git"
)

// ErrRemoteRestackMismatch reports that GitHub rewrote a drained branch into
// something other than the local restack, so neither side can be trusted to
// replace the other without a person looking.
var ErrRemoteRestackMismatch = errors.New("GitHub's rewrite does not match the local restack")

// ReuseDrainRestack keeps CI attached to the commits GitHub already created
// after a native stack merge. Only adopt a complete linear chain equivalent
// to the local restack. The returned tips pin the subsequent metadata submit.
func (e *engineImpl) ReuseDrainRestack(ctx context.Context, names []string, before RevisionMap) (RevisionMap, error) {
	if len(names) == 0 || len(before) != len(names) {
		return nil, nil
	}
	remote := e.GetRemote(ctx)
	remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
	defer cancel()
	heads, err := e.git.FetchRemoteShas(remoteCtx, remote)
	if err != nil {
		return nil, err
	}
	tips := make(RevisionMap, len(names))
	rewritten := false
	for _, name := range names {
		if heads[name] == "" {
			return nil, fmt.Errorf("missing remote branch %s during drain", name)
		}
		tips[name] = heads[name]
		if tips[name] != before[name] {
			rewritten = true
		}
	}
	if !rewritten {
		return nil, nil // GitHub left the restack to us.
	}
	// Keep remote-tracking refs current even when submit skips every
	// branch push. Verify the exact tips advertised above.
	if err := e.FetchRemote(remoteCtx, RemoteFetchRequest{Remote: remote, Branches: names}); err != nil {
		return nil, err
	}

	branches := BranchesFromNames(e, names)
	local := e.BatchRevisions(ctx, branches)
	// Compare the published chain. Applying the verified tips leaves each
	// local ownership edge (including a worktree anchor) intact.
	topology := e.StackSnapshot(ctx, SortStrategyAlphabetical)
	parent := e.Trunk()
	base, err := parent.Revision(ctx)
	if err != nil {
		return nil, err
	}
	remoteBase := base
	prepared := PreparedRestack{owner: e, steps: make(map[string]preparedStep, len(names))}
	for _, branch := range branches {
		name := branch.Name()
		if branch.LockReason() != LockReasonDraining || branch.IsFrozen() || topology.PRBase(name) != parent.Name() ||
			local[name] == "" || !e.sameChanges(ctx, git.RevRange{Base: base, Head: local[name]}, git.RevRange{Base: remoteBase, Head: tips[name]}) {
			return nil, fmt.Errorf("branch %s: %w", name, ErrRemoteRestackMismatch)
		}
		prepared.steps[name] = preparedStep{
			item: RestackPlanItem{
				Action: RestackPlanApplyValidated, Branch: name, NewParent: parent.Name(),
				ParentRev: remoteBase, TargetRev: tips[name],
			},
			expectedTip: local[name], expectedParent: base,
		}
		parent, base, remoteBase = branch, local[name], tips[name]
	}

	// Use the normal checkout holds, parent guards and paired ref writes.
	result, err := e.ApplyRestack(ctx, branches, prepared, RestackOpts{})
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if result.Results[name].NewRev != tips[name] {
			return nil, fmt.Errorf("could not adopt remote restack of %s: %s", name, result.Results[name].HeldBy)
		}
	}
	return tips, nil
}
