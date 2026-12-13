package engine

import (
	"context"
	"iter"
	"slices"
)

// StackNode represents a branch within a stack snapshot.
type StackNode struct {
	Branch   BranchSnapshot
	Parent   string
	Children BranchNames
	Depth    int
	IsTrunk  bool
}

// StackGraph adapts a snapshot for commands working with Branch handles.
// Nodes and topology are detached. Methods returning Branches explicitly
// resolve live handles so mutation callers can still perform fresh checks.
type StackGraph struct {
	snapshot *StackSnapshot
	lookup   BranchLookup
}

// DepthGroup contains the ordered branches at a single stack depth.
type DepthGroup struct {
	Depth    int
	Branches Branches
}

// BuildStackGraph filters a captured view. A retained branch whose parent
// was filtered out becomes a root, as with a missing parent.
func BuildStackGraph(ctx context.Context, eng StackView, strategy SortStrategy, filter func(BranchSnapshot) bool) *StackGraph {
	s := eng.StackSnapshot(ctx, strategy)
	if filter != nil {
		allowed := make([]snapshotNode, 0, len(s.names))
		for _, name := range s.names {
			b := s.nodes[name].BranchSnapshot
			if filter(b) {
				allowed = append(allowed, snapshotNode{BranchSnapshot: b})
			}
		}
		if len(allowed) != len(s.names) {
			filtered := newStackSnapshot(s.trunk, s.current, allowed, strategy)
			filtered.generation = s.generation
			s = filtered
		}
	}
	return &StackGraph{snapshot: s, lookup: eng}
}

// Snapshot returns the immutable topology backing this graph, including any
// filtering applied at construction. Capture a new graph after mutations.
func (g *StackGraph) Snapshot() *StackSnapshot { return g.snapshot }

// Graph constructs a full StackGraph for the current engine state.
func (e *engineImpl) Graph(ctx context.Context, strategy SortStrategy) *StackGraph {
	return BuildStackGraph(ctx, e, strategy, nil)
}

// GetNode returns the StackNode for a branch by name, or nil if not found.
func (g *StackGraph) GetNode(branchName string) *StackNode {
	b, ok := g.snapshot.Branch(branchName)
	if !ok {
		return nil
	}
	return &StackNode{
		Branch:   b,
		Parent:   g.snapshot.parent(branchName),
		Children: g.snapshot.Children(branchName),
		Depth:    b.Depth,
		IsTrunk:  branchName == g.snapshot.trunk,
	}
}

// Node returns the StackNode for the given branch.
func (g *StackGraph) Node(branch Branch) *StackNode {
	return g.GetNode(branch.Name())
}

// CurrentBranch returns the name of the currently checked-out branch.
func (g *StackGraph) CurrentBranch() string {
	return g.snapshot.current
}

// TrunkName returns the trunk/main branch name.
func (g *StackGraph) TrunkName() string {
	return g.snapshot.trunk
}

// RootBranches returns all root branch names (branches with no parent in the graph).
func (g *StackGraph) RootBranches() BranchNames {
	return g.snapshot.RootBranches()
}

// Children returns the child branch names for the given branch.
func (g *StackGraph) Children(branch Branch) BranchNames {
	return g.snapshot.Children(branch.Name())
}

// ChildBranches returns the child branches for the given branch.
func (g *StackGraph) ChildBranches(branch Branch) Branches {
	return g.resolve(g.snapshot.childrenOf(branch.Name()))
}

// The snapshot indexes each name exactly once, so no deduplication is needed.
func (g *StackGraph) resolve(names BranchNames) Branches {
	if names == nil {
		return nil
	}
	branches := make(Branches, len(names))
	for i, name := range names {
		branches[i] = g.lookup.GetBranch(name)
	}
	return branches
}

// Parent returns the parent branch name (empty string if none).
func (g *StackGraph) Parent(branch Branch) string {
	return g.snapshot.parent(branch.Name())
}

// IsDescendant reports whether potentialDescendant is strictly below branch.
func (g *StackGraph) IsDescendant(branch Branch, potentialDescendant Branch) bool {
	return g.isAncestorOf(branch.Name(), potentialDescendant.Name())
}

// DepthGroups returns the graph's branches grouped by depth in traversal order.
func (g *StackGraph) DepthGroups() []DepthGroup {
	var groups []DepthGroup
	for _, root := range g.snapshot.top {
		for _, name := range g.snapshot.Subtree(root) {
			depth := g.snapshot.nodes[name].Depth
			if depth == len(groups) {
				groups = append(groups, DepthGroup{Depth: depth})
			}
			group := &groups[depth]
			group.Branches = append(group.Branches, g.lookup.GetBranch(name))
		}
	}
	return groups
}

// DepthGroupsSeq yields the graph's depth groups in order.
func (g *StackGraph) DepthGroupsSeq() iter.Seq[DepthGroup] {
	return func(yield func(DepthGroup) bool) {
		for _, group := range g.DepthGroups() {
			if !yield(group) {
				return
			}
		}
	}
}

// Range returns branches matching the provided StackRange, ordered the same as the legacy
// GetRelativeStack implementation: ancestors (oldest to nearest), current, then descendants.
// Descendants are traversed depth-first using the graph's pre-sorted children.
func (g *StackGraph) Range(branch Branch, rng StackRange) Branches {
	return g.resolve(g.snapshot.Range(branch.Name(), rng))
}

// Range lists related branch names in parent-first order without resolving
// live handles. Ancestors exclude trunk and descendants exclude siblings.
func (s *StackSnapshot) Range(start string, rng StackRange) BranchNames {
	if s.nodes[start] == nil {
		return nil
	}

	var names BranchNames
	if rng.RecursiveParents {
		for p := s.parent(start); p != "" && p != s.trunk; p = s.parent(p) {
			names = append(names, p)
		}
		slices.Reverse(names)
	}
	if rng.IncludeCurrent {
		names = append(names, start)
	}
	if rng.RecursiveChildren {
		names = append(names, s.Subtree(start)[1:]...)
	}
	return names
}

// IsLeaf returns true if the branch has no children in the graph.
//
// Note: Returns true if the branch is not in the graph (nil node). Callers that need
// fail-safe behavior (treating unknown branches as non-leaves) should check GetNode()
// first, as merge.MergeBranches.AllAreLeaves does.
func (g *StackGraph) IsLeaf(branch Branch) bool {
	return len(g.snapshot.childrenOf(branch.Name())) == 0
}

// CollectBranches returns all branches in depth-first order including root.
func (g *StackGraph) CollectBranches(root Branch) Branches {
	return g.resolve(g.snapshot.Subtree(root.Name()))
}

// IsRelated returns true if either branch is an ancestor or descendant of the other.
func (g *StackGraph) IsRelated(branch1, branch2 Branch) bool {
	name1 := branch1.Name()
	name2 := branch2.Name()

	if name1 == name2 {
		return true
	}

	// Check if branch2 is a descendant of branch1
	if g.isAncestorOf(name1, name2) {
		return true
	}

	// Check if branch1 is a descendant of branch2
	return g.isAncestorOf(name2, name1)
}

// isAncestorOf returns true if ancestor is an ancestor of descendant.
func (g *StackGraph) isAncestorOf(ancestor, descendant string) bool {
	for p := g.snapshot.parent(descendant); p != ""; p = g.snapshot.parent(p) {
		if p == ancestor {
			return true
		}
	}
	return false
}

// Upstack returns children of the branch (upstack).
func (g *StackGraph) Upstack(branch Branch, current CurrentBranchMode) Branches {
	return g.Range(branch, StackRangeUpstack(current))
}

// Downstack returns parents of the branch (downstack).
func (g *StackGraph) Downstack(branch Branch, current CurrentBranchMode) Branches {
	return g.Range(branch, StackRangeDownstack(current))
}

// FullStack returns the entire stack (parents + current + children).
func (g *StackGraph) FullStack(branch Branch) Branches {
	return g.Range(branch, StackRangeFull())
}

// OwningTrunk walks up the parent chain from branch and returns the first
// branch named in trunks (including branch itself). It falls back to the
// graph's primary trunk when no configured trunk is found on the chain.
func (g *StackGraph) OwningTrunk(branch Branch, trunks BranchNames) string {
	for name := branch.Name(); name != ""; name = g.snapshot.parent(name) {
		if trunks.Contains(name) {
			return name
		}
	}
	return g.snapshot.trunk
}
