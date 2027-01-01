package stackview

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
)

// StackInfo is the detached input to merge and shipping plans. Keep the
// source snapshot out of long-lived plans and worktree sessions.
type StackInfo struct {
	RootBranch  string             // Stack root branch name (direct child of trunk)
	AllBranches engine.BranchNames // All branches in the stack (root to tip, in order)
	PRCount     int                // Number of PRs in this stack
	Scope       engine.Scope       // Stack scope if any
}

// Stacks is an ordered collection of independent stacks.
type Stacks []StackInfo

// Label returns the display label for a stack.
func (s StackInfo) Label() string {
	unit := "branches"
	if len(s.AllBranches) == 1 {
		unit = "branch"
	}
	label := fmt.Sprintf("%s (%d %s", s.RootBranch, len(s.AllBranches), unit)
	if s.PRCount == 1 {
		label += ", 1 PR"
	} else if s.PRCount > 0 {
		label += fmt.Sprintf(", %d PRs", s.PRCount)
	}
	if s.Scope.IsDefined() {
		label += fmt.Sprintf(", scope: %s", s.Scope)
	}
	return label + ")"
}

// FilterByRoots returns stacks selected by root name, preserving selection order.
// If selectedRoots is empty, returns all stacks.
func (stacks Stacks) FilterByRoots(selectedRoots engine.BranchNames) Stacks {
	if len(selectedRoots) == 0 {
		return stacks
	}
	byRoot := make(map[string]StackInfo, len(stacks))
	for _, stack := range stacks {
		byRoot[stack.RootBranch] = stack
	}
	filtered := make(Stacks, 0, len(selectedRoots))
	for _, root := range selectedRoots {
		if stack, ok := byRoot[root]; ok {
			filtered = append(filtered, stack)
		}
	}
	return filtered
}

// AllBranchNames returns every branch of every stack, in stack order.
func (stacks Stacks) AllBranchNames() engine.BranchNames {
	var names engine.BranchNames
	for _, stack := range stacks {
		names = append(names, stack.AllBranches...)
	}
	return names
}

// DiscoverStacks returns all independent stacks rooted at trunk, with
// siblings ordered alphabetically. Each stack is represented by its root
// branch (direct child of trunk) and includes all branches in the stack in
// topological order.
func DiscoverStacks(ctx context.Context, eng engine.StackView) Stacks {
	return DiscoverStacksWithSort(ctx, eng, engine.SortStrategyAlphabetical)
}

// DiscoverStacksWithSort is like DiscoverStacks but allows specifying the sort
// strategy. Use SortStrategySmart to match the ordering of `stackit tree`.
func DiscoverStacksWithSort(ctx context.Context, eng engine.StackView, strategy engine.SortStrategy) Stacks {
	return DescribeStacks(eng.StackSnapshot(ctx, strategy).IndependentStacks())
}

// DescribeStacks detaches stack information from the engine snapshot.
func DescribeStacks(selection engine.Stacks) Stacks {
	stacks := make(Stacks, 0, len(selection))
	for _, stack := range selection {
		stacks = append(stacks, StackInfo{
			RootBranch:  stack.Root().Name,
			AllBranches: stack.Branches(),
			PRCount:     stack.PRCount(),
			Scope:       stack.Scope(),
		})
	}
	return stacks
}
