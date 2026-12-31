package engine

import (
	"context"

	"github.com/getstackit/stackit/internal/git"
)

// DisplayReader separates operation-scoped local facts from the expensive
// reads a particular response needs. Mutation paths must check refs afresh.
type DisplayReader interface {
	SnapshotForDisplay(ctx context.Context, strategy SortStrategy) DisplaySnapshot
	ReadDisplayBranches(ctx context.Context, snapshot DisplaySnapshot, names BranchNames) map[string]BranchDisplay
	RecentSnapshotCommits(ctx context.Context, snapshot DisplaySnapshot, count int) []git.RecentCommit
}

// DisplaySnapshot pins local refs for history, diff, and status reads. Pure
// topology callers can use StackSnapshot without paying for Git enrichment.
type DisplaySnapshot struct {
	*StackSnapshot
	revisions    RevisionMap
	descriptions map[string]git.StackDescription
}

// SnapshotForDisplay retries if the watcher published a new generation
// while the local Git reads were in flight. No lock spans a subprocess.
func (e *engineImpl) SnapshotForDisplay(ctx context.Context, strategy SortStrategy) DisplaySnapshot {
	for {
		s := e.StackSnapshot(ctx, strategy)
		refs := make([]string, len(s.names))
		for i, name := range s.names {
			refs[i] = git.BranchRefName(name)
		}
		tips := e.readRevisions(ctx, refs)
		revisions := make(RevisionMap, len(tips))
		for i, name := range s.names {
			revisions[name] = tips[refs[i]]
		}
		var ids []string
		for _, root := range s.childrenOf(s.trunk) {
			if id := s.nodes[root].StackID; id != "" {
				ids = append(ids, id)
			}
		}
		descriptions := e.metadata.ReadStackDescriptions(ctx, ids)
		e.mu.RLock()
		unchanged := e.state.generation == s.generation
		e.mu.RUnlock()
		if unchanged || ctx.Err() != nil {
			return DisplaySnapshot{StackSnapshot: s, revisions: revisions, descriptions: descriptions}
		}
	}
}

// Description returns the stack description captured for a root.
func (s DisplaySnapshot) Description(root string) git.StackDescription {
	b, _ := s.Branch(root)
	return s.descriptions[b.StackID]
}

// NeedsRestack compares the recorded divergence point with the captured parent tip.
func (s DisplaySnapshot) NeedsRestack(name string) bool {
	b := s.nodes[name]
	if b == nil || b.Parent == "" {
		return false
	}
	parent := b.Parent
	if b.IsWorktreeAnchor() && b.WorktreeBase != "" {
		parent = b.WorktreeBase
	} else if owner := s.nodes[parent]; owner != nil && owner.IsWorktreeAnchor() && owner.WorktreeBase != "" {
		parent = owner.WorktreeBase
	}
	return b.ParentBranchRevision == "" || b.ParentBranchRevision != s.revisions[parent]
}

// BranchDisplay contains batched, best-effort Git results for a single branch.
type BranchDisplay struct {
	Remote  BranchRemoteStatus
	Stat    BranchStat
	Commits git.Commits
	Info    git.CommitInfo
}

// ReadDisplayBranches joins all Git data by immutable revision. Remote
// status still needs just one listing across the entire selection.
func (e *engineImpl) ReadDisplayBranches(ctx context.Context, s DisplaySnapshot, names BranchNames) map[string]BranchDisplay {
	ranges := s.BranchRanges(names)
	commits := e.git.ReadCommitRanges(ctx, ranges.HistoryRanges()...)
	diffs := e.readBranchDiffs(ctx, ranges, git.DiffStats)
	info := e.git.ReadCommitInfo(ctx, ranges.Heads()...)
	remote := e.readRemoteStatuses(ctx, names, s.revisions)
	result := make(map[string]BranchDisplay, len(names))
	for _, name := range names {
		head := s.revisions[name]
		tip, _ := info.Get(head)
		rr, _ := ranges.Get(name)
		records, _ := commits.Get(rr.String())
		diff := diffs[name]
		result[name] = BranchDisplay{
			Remote:  remote[name],
			Info:    tip,
			Commits: records,
			Stat: BranchStat{
				ShortSHA:     git.ShortRevision(head, 0),
				CommitCount:  len(records),
				LinesAdded:   diff.Added,
				LinesDeleted: diff.Deleted,
			},
		}
	}
	return result
}

// RecentSnapshotCommits reads history from the same trunk tip as the stacks.
func (e *engineImpl) RecentSnapshotCommits(ctx context.Context, s DisplaySnapshot, count int) []git.RecentCommit {
	if head := s.revisions[s.trunk]; head != "" {
		commits, _ := e.git.GetRecentCommits(ctx, head, count)
		return commits
	}
	return nil
}
