package engine

import (
	"context"
	"fmt"
	"iter"

	"github.com/getstackit/stackit/internal/git"
)

// BranchRanges is an ordered batch of resolved endpoints. Live reads retain
// per-branch failures so history consumers can distinguish them from empty
// branches. Display reads may have a tip without a usable base.
type BranchRanges struct {
	order    BranchNames
	trunk    string
	byBranch git.ReadResults[git.RevRange]
}

// Get returns the endpoints or the read error for one branch.
func (r BranchRanges) Get(name string) (git.RevRange, error) {
	return r.byBranch.Get(name)
}

// resolved yields successful reads in request order.
func (r BranchRanges) resolved() iter.Seq2[string, git.RevRange] {
	return func(yield func(string, git.RevRange) bool) {
		for _, name := range r.order {
			if rr, err := r.Get(name); err == nil && !yield(name, rr) {
				return
			}
		}
	}
}

// changed yields only ranges that need a diff or commit count.
func (r BranchRanges) changed() iter.Seq2[string, git.RevRange] {
	return func(yield func(string, git.RevRange) bool) {
		for name, rr := range r.resolved() {
			if rr.Base != "" && rr.Head != "" && rr.Base != rr.Head && !yield(name, rr) {
				return
			}
		}
	}
}

// Heads includes known tips even if a parent could not be resolved.
func (r BranchRanges) Heads() []string {
	heads := make([]string, 0, len(r.order))
	for _, rr := range r.resolved() {
		if rr.Head != "" {
			heads = append(heads, rr.Head)
		}
	}
	return heads
}

// HistoryRanges excludes trunk and incomplete ranges. Passing an empty
// base to Git would walk the entire history. Equal endpoints are valid.
func (r BranchRanges) HistoryRanges() []git.RevRange {
	ranges := make([]git.RevRange, 0, len(r.order))
	for name, rr := range r.resolved() {
		if name != r.trunk && rr.Head != "" && rr.Base != "" {
			ranges = append(ranges, rr)
		}
	}
	return ranges
}

// BranchRanges uses only the pinned display revisions.
func (s DisplaySnapshot) BranchRanges(names BranchNames) BranchRanges {
	r := BranchRanges{order: names.Clone(), trunk: s.trunk}
	for _, name := range names {
		rr := s.RevisionRange(name)
		if rr.Head == "" {
			r.byBranch.Fail(name, fmt.Errorf("no captured revision for %s", name))
			continue
		}
		r.byBranch.Set(name, rr)
	}
	return r
}

// RevisionRange uses the recorded divergence point, falling back to the
// captured parent tip only for legacy metadata.
func (s DisplaySnapshot) RevisionRange(name string) git.RevRange {
	b := s.nodes[name]
	if b == nil || b.Parent == "" {
		return git.RevRange{Head: s.revisions[name]}
	}
	base := b.ParentBranchRevision
	if base == "" {
		base = s.revisions[b.Parent]
	}
	return git.RevRange{Base: base, Head: s.revisions[name]}
}

// readBranchRanges keeps command reads fresh. Capture each parent once so
// a fallback uses the same ref we asked Git to resolve.
func (e *engineImpl) readBranchRanges(ctx context.Context, branches Branches) BranchRanges {
	refs := make([]string, 2*len(branches))
	names, parents := refs[:len(branches)], refs[len(branches):]
	for i, branch := range branches {
		names[i], parents[i] = branch.Name(), branch.ParentOrTrunk()
	}
	r := BranchRanges{order: names, trunk: e.Trunk().Name()}
	revs := e.git.ReadRevisions(ctx, refs...)
	metas := e.metadata.ReadMetadata(ctx, r.order...)
	for i, name := range r.order {
		head, err := revs.Get(name)
		if err != nil {
			r.byBranch.Fail(name, err)
			continue
		}
		if name == r.trunk {
			r.byBranch.Set(name, git.RevRange{Base: head, Head: head})
			continue
		}
		meta, err := metas.Get(name)
		if err != nil {
			r.byBranch.Fail(name, err)
			continue
		}
		base := getStringValue(meta.GetParentBranchRevision())
		if base == "" {
			base, err = revs.Get(parents[i])
		}
		r.byBranch.Record(name, git.RevRange{Base: base, Head: head}, err)
	}
	return r
}
