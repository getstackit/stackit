package engine

import (
	"context"

	"github.com/getstackit/stackit/internal/git"
)

// StackSnapshot captures both metadata tiers. Read HEAD once for external
// checkouts, retrying if a rebuild published new state during that read.
// Git I/O and indexing never run under the engine lock.
func (e *engineImpl) StackSnapshot(ctx context.Context, strategy SortStrategy) *StackSnapshot {
	e.ensureSharedLoaded()
	e.ensureLocalLoaded()
	for {
		e.mu.RLock()
		generation := e.state.generation
		e.mu.RUnlock()

		current, _ := e.git.GetCurrentBranch(ctx)

		e.mu.RLock()
		if generation != e.state.generation && ctx.Err() == nil {
			e.mu.RUnlock()
			continue
		}
		generation = e.state.generation
		trunk := e.trunk
		current = git.ResolveBranchNameCase(current, e.state.branches)
		nodes := e.state.snapshotNodes()
		e.mu.RUnlock()

		s := newStackSnapshot(trunk, current, nodes, strategy)
		s.generation = generation
		return s
	}
}

// snapshotNodes copies only value fields and the private, immutable PR
// records. The caller holds the engine read lock.
func (s *stateCore) snapshotNodes() []snapshotNode {
	branches := make([]snapshotNode, len(s.branches))
	for i, name := range s.branches {
		b := &branches[i]
		b.Name = name
		if state := s.branchState[name]; state != nil {
			b.Parent = state.Parent
			b.ParentBranchRevision = state.ParentBranchRevision
			b.ExplicitScope = state.Scope
			b.LockReason = state.LockReason
			b.Frozen = state.Frozen
			b.BranchType = state.BranchType
			b.WorktreeBase = state.WorktreeBase
			b.StackID = state.stackID
			b.pr = state.pr
		}
	}
	return branches
}
