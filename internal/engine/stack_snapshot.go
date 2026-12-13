package engine

import (
	"cmp"
	"slices"

	"github.com/getstackit/stackit/internal/git"
)

// BranchSnapshot contains local branch facts. Values returned by Branch are
// detached copies. Parent preserves a missing parent name for diagnostics.
type BranchSnapshot struct {
	Name                 string
	Parent               string
	ParentBranchRevision string
	ExplicitScope        Scope
	Scope                Scope
	LockReason           LockReason
	Frozen               bool
	BranchType           git.BranchType
	StackID              string
	Depth                int
	pr                   *PrInfo
}

// PRInfo returns a copy, including the optional PR number.
func (b BranchSnapshot) PRInfo() *PrInfo {
	if b.pr == nil {
		return nil
	}
	pr := *b.pr
	if pr.number != nil {
		pr.number = new(*pr.number)
	}
	return &pr
}

// HasPR reports whether this branch has a recorded PR number.
func (b BranchSnapshot) HasPR() bool { return b.pr != nil && b.pr.number != nil }

// IsWorktreeAnchor reports whether this branch represents a managed worktree.
func (b BranchSnapshot) IsWorktreeAnchor() bool { return b.BranchType == git.BranchTypeWorktreeAnchor }

// snapshotNode owns all indexes for one branch. Only the detached
// BranchSnapshot and copies of children cross the snapshot boundary.
type snapshotNode struct {
	BranchSnapshot
	children      BranchNames
	componentRoot string
	stackRoot     string
	prBase        string
	visit         visitState
	active        bool
}

type visitState uint8

const (
	unvisited visitState = iota
	visiting
	indexed
)

// StackSnapshot is an immutable, operation-scoped view. It has no engine or
// Git handles. All indexes are complete before the snapshot is published.
type StackSnapshot struct {
	generation uint64
	trunk      string
	current    string
	names      BranchNames
	nodes      map[string]*snapshotNode
	top        BranchNames
	cyclic     BranchNames
}

// NewStackSnapshot builds a view from values in branch-list order. Depth and
// effective scope are derived from Parent and ExplicitScope.
func NewStackSnapshot(trunk, current string, branches []BranchSnapshot, strategy SortStrategy) *StackSnapshot {
	nodes := make([]snapshotNode, len(branches))
	for i, b := range branches {
		nodes[i].BranchSnapshot = b
	}
	return newStackSnapshot(trunk, current, nodes, strategy)
}

// newStackSnapshot takes ownership of nodes.
func newStackSnapshot(trunk, current string, nodes []snapshotNode, strategy SortStrategy) *StackSnapshot {
	s := &StackSnapshot{
		trunk:   trunk,
		current: current,
		names:   make(BranchNames, 0, len(nodes)),
		nodes:   make(map[string]*snapshotNode, len(nodes)),
	}
	for i := range nodes {
		b := &nodes[i]
		if b.Name == "" || s.nodes[b.Name] != nil {
			continue
		}
		if b.Name == trunk {
			b.Parent = ""
		}
		s.names = append(s.names, b.Name)
		s.nodes[b.Name] = b
	}

	s.indexParents()
	s.orderChildren(strategy)
	return s
}

// Walk each parent edge once, unwinding paths parent-first. A repeated
// visiting node identifies exactly the cyclic suffix. Discard all edges
// within it so the result is independent of input order and unaffected
// stacks and descendants remain browsable. Never repair stored metadata here.
func (s *StackSnapshot) indexParents() {
	var path []*snapshotNode
	for _, name := range s.names {
		path = path[:0]
		b := s.nodes[name]
		for b != nil && b.visit == unvisited {
			b.visit = visiting
			path = append(path, b)
			b = s.nodes[b.Parent]
		}
		if b != nil && b.visit == visiting {
			for _, member := range slices.Backward(path) {
				s.cyclic = append(s.cyclic, member.Name)
				member.Parent = ""
				if member == b {
					break
				}
			}
		}
		for _, child := range slices.Backward(path) {
			s.indexBranch(child)
			child.visit = indexed
		}
	}
	slices.Sort(s.cyclic)
	slices.Sort(s.top)
}

func (s *StackSnapshot) indexBranch(b *snapshotNode) {
	b.Depth = 0
	b.Scope = b.ExplicitScope
	parent := s.nodes[b.Parent]
	b.prBase = b.Parent
	if parent != nil && parent.IsWorktreeAnchor() {
		b.prBase = parent.prBase
	}
	if parent == nil {
		s.top = append(s.top, b.Name)
		b.componentRoot = b.Name
	} else {
		parent.children = append(parent.children, b.Name)
		b.Depth = parent.Depth + 1
		if b.Parent == s.trunk {
			b.componentRoot = b.Name
			b.stackRoot = b.Name
		} else {
			b.componentRoot = parent.componentRoot
			b.stackRoot = parent.stackRoot
			if b.Scope.IsEmpty() {
				b.Scope = parent.Scope
			}
		}
	}
	if b.Scope.IsNone() {
		b.Scope = Empty()
	}
}

func (s *StackSnapshot) orderChildren(strategy SortStrategy) {
	if strategy == SortStrategySmart {
		for b := s.nodes[s.current]; b != nil; b = s.nodes[b.Parent] {
			b.active = true
		}
	}
	for _, node := range s.nodes {
		children := node.children
		if len(children) < 2 {
			continue
		}
		if strategy != SortStrategySmart {
			slices.Sort(children)
			continue
		}
		slices.SortFunc(children, func(a, b string) int {
			aActive, bActive := s.nodes[a].active, s.nodes[b].active
			switch {
			case aActive && !bActive:
				return -1
			case bActive && !aActive:
				return 1
			default:
				return cmp.Compare(b, a)
			}
		})
	}
}

func (s *StackSnapshot) depth(name string) int {
	if b := s.nodes[name]; b != nil {
		return b.Depth
	}
	return 0
}

// parent returns only edges within the captured forest.
func (s *StackSnapshot) parent(name string) string {
	if b := s.nodes[name]; b != nil && s.nodes[b.Parent] != nil {
		return b.Parent
	}
	return ""
}

// PRBase skips local worktree anchors. Preserve a missing parent name so a
// caller can diagnose the broken edge instead of silently targeting trunk.
func (s *StackSnapshot) PRBase(name string) string {
	if b := s.nodes[name]; b != nil && b.prBase != "" {
		return b.prBase
	}
	return s.trunk
}

// Generation identifies the branch list and metadata version within one
// engine. It does not version HEAD or the contents of Git refs.
func (s *StackSnapshot) Generation() uint64 { return s.generation }

// TrunkName returns the configured trunk.
func (s *StackSnapshot) TrunkName() string { return s.trunk }

// CurrentBranch returns the checked-out branch, or "" for detached HEAD.
func (s *StackSnapshot) CurrentBranch() string { return s.current }

// BranchNames returns all names in repository order.
func (s *StackSnapshot) BranchNames() BranchNames { return s.names.Clone() }

// Branch returns a copy of the branch facts, if present.
func (s *StackSnapshot) Branch(name string) (BranchSnapshot, bool) {
	if b := s.nodes[name]; b != nil {
		return b.BranchSnapshot, true
	}
	return BranchSnapshot{}, false
}

// Children returns the ordered immediate children of name.
func (s *StackSnapshot) Children(name string) BranchNames { return s.childrenOf(name).Clone() }

func (s *StackSnapshot) childrenOf(name string) BranchNames {
	if node := s.nodes[name]; node != nil {
		return node.children
	}
	return nil
}

// RootBranches returns the forest roots, including trunk and orphans.
func (s *StackSnapshot) RootBranches() BranchNames { return s.top.Clone() }

// StackRoot returns the direct child of trunk owning name in constant time,
// or "" if name is not in a stack rooted at trunk.
func (s *StackSnapshot) StackRoot(name string) string {
	if node := s.nodes[name]; node != nil {
		return node.stackRoot
	}
	return ""
}

// ComponentRoot groups disconnected subtrees independently as well as
// splitting stacks at trunk. An unknown name forms its own group.
func (s *StackSnapshot) ComponentRoot(name string) string {
	if node := s.nodes[name]; node != nil {
		return node.componentRoot
	}
	return name
}

// CyclicBranches returns the sorted names whose cyclic parent edges were ignored.
func (s *StackSnapshot) CyclicBranches() BranchNames { return s.cyclic.Clone() }

// Subtree returns root and its descendants in depth-first order.
func (s *StackSnapshot) Subtree(root string) BranchNames {
	if s.nodes[root] == nil {
		return nil
	}
	var names BranchNames
	pending := BranchNames{root}
	for len(pending) > 0 {
		name := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		names = append(names, name)
		for _, child := range slices.Backward(s.nodes[name].children) {
			pending = append(pending, child)
		}
	}
	return names
}
