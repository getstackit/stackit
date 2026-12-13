package engine

import (
	"fmt"
	"iter"
)

// Stack is a direct child of trunk and its descendants, bound to the
// snapshot that determined their order. The root is always the first member.
type Stack struct {
	snapshot *StackSnapshot
	members  BranchNames
}

// Stack returns the independent stack rooted at root, if present.
func (s *StackSnapshot) Stack(root string) (Stack, bool) {
	if root == "" || s.StackRoot(root) != root {
		return Stack{}, false
	}
	return Stack{snapshot: s, members: s.Subtree(root)}, true
}

// Stacks is an ordered selection of independent stacks.
type Stacks []Stack

// AllBranchNames returns all members in stack order for batched reads.
func (stacks Stacks) AllBranchNames() BranchNames {
	var names BranchNames
	for _, stack := range stacks {
		names = append(names, stack.members...)
	}
	return names
}

// IndependentStacks returns all stacks in the snapshot's sibling order.
func (s *StackSnapshot) IndependentStacks() Stacks {
	roots := s.childrenOf(s.trunk)
	stacks := make(Stacks, 0, len(roots))
	for _, root := range roots {
		stacks = append(stacks, Stack{snapshot: s, members: s.Subtree(root)})
	}
	return stacks
}

// SelectStacks preserves requested order and rejects missing roots before
// returning any work. An empty selection means all independent stacks.
func (s *StackSnapshot) SelectStacks(roots BranchNames) (Stacks, error) {
	if len(roots) == 0 {
		return s.IndependentStacks(), nil
	}
	stacks := make(Stacks, 0, len(roots))
	for _, root := range roots {
		stack, ok := s.Stack(root)
		if !ok {
			return nil, fmt.Errorf("stack root %s not found", root)
		}
		stacks = append(stacks, stack)
	}
	return stacks, nil
}

// Root returns the captured root branch.
func (s Stack) Root() BranchSnapshot { return s.snapshot.nodes[s.members[0]].BranchSnapshot }

// Branches returns all member names, root first, in depth-first order.
func (s Stack) Branches() BranchNames { return s.members.Clone() }

// Scope returns the root's effective scope.
func (s Stack) Scope() Scope { return s.Root().Scope }

// IsCurrent reports whether the checked-out branch belongs to this stack.
func (s Stack) IsCurrent() bool { return s.snapshot.StackRoot(s.snapshot.current) == s.members[0] }

// HasWorktree reports whether the root is a managed worktree anchor.
func (s Stack) HasWorktree() bool { return s.Root().IsWorktreeAnchor() }

// PRCount counts recorded PRs across all members, including the root.
func (s Stack) PRCount() int {
	count := 0
	for _, name := range s.members {
		if s.snapshot.nodes[name].HasPR() {
			count++
		}
	}
	return count
}

func (s Stack) displayMembers() BranchNames {
	if s.HasWorktree() {
		return s.members[1:]
	}
	return s.members
}

// DisplayCount excludes the synthetic worktree anchor.
func (s Stack) DisplayCount() int { return len(s.displayMembers()) }

// DisplayBranches yields detached branch facts with a worktree anchor
// hidden and its descendants shifted up one level. The stored tree stays
// intact for command callers.
func (s Stack) DisplayBranches() iter.Seq[BranchSnapshot] {
	return func(yield func(BranchSnapshot) bool) {
		anchor := s.HasWorktree()
		for _, name := range s.displayMembers() {
			b := s.snapshot.nodes[name].BranchSnapshot
			if anchor {
				if b.Parent == s.members[0] {
					b.Parent = ""
				}
				b.Depth--
			}
			if !yield(b) {
				return
			}
		}
	}
}
