package actions

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/getstackit/stackit/internal/engine"
)

type restackDependencyPosition struct {
	level int
	cycle string
}

// scheduleRestackGroups keeps each ownership stack together, ordering groups
// so a selected --from source settles before we plan any dependent replay.
// Follow even unselected sources to detect cycles when a scope or hold
// excludes some of their members.
func scheduleRestackGroups(topology *engine.StackSnapshot, groups []restackBranchGroup) ([]restackBranchGroup, []RestackWorktreeHold) {
	selected := make(map[string]bool)
	for _, group := range groups {
		for _, branch := range group.branches {
			selected[topology.StackRoot(branch.Name())] = true
		}
	}
	positions := make(map[string]restackDependencyPosition)
	visiting := make(map[string]bool)
	var visit func(string) restackDependencyPosition
	visit = func(root string) restackDependencyPosition {
		if position, ok := positions[root]; ok {
			return position
		}
		if visiting[root] {
			return restackDependencyPosition{cycle: topology.WorktreeDependency(root)}
		}

		visiting[root] = true
		var position restackDependencyPosition
		if source := topology.StackRoot(topology.WorktreeDependency(root)); source != "" {
			position = visit(source)
			if position.cycle == "" && selected[source] {
				position.level++
			}
		}
		delete(visiting, root)
		positions[root] = position
		return position
	}

	var scheduled []restackBranchGroup
	var holds []RestackWorktreeHold
	held := make(map[string]bool)
	for _, group := range groups {
		batches := make(map[int]int)
		for _, branch := range group.branches {
			root := topology.StackRoot(branch.Name())
			position := visit(root)
			if position.cycle != "" {
				if !held[root] {
					held[root] = true
					holds = append(holds, RestackWorktreeHold{
						Scope: RestackWorktreeHoldStack, StackRoot: root, Branch: root,
						Reason: fmt.Sprintf("worktree dependency cycle through %s. Run 'stackit worktree list --tree' to inspect the source branches", position.cycle),
					})
				}
				continue
			}
			index, ok := batches[position.level]
			if !ok {
				index = len(scheduled)
				batches[position.level] = index
				scheduled = append(scheduled, restackBranchGroup{rootBranch: group.rootBranch, level: position.level})
			}
			scheduled[index].branches = append(scheduled[index].branches, branch)
		}
	}
	slices.SortStableFunc(scheduled, func(a, b restackBranchGroup) int { return cmp.Compare(a.level, b.level) })
	return scheduled, holds
}

// OrderRestackSelection orders selected branches for a preview using the same
// dependency schedule as execution. The input must be parent-first within each stack.
func OrderRestackSelection(topology *engine.StackSnapshot, branches engine.Branches) (engine.Branches, []RestackWorktreeHold) {
	groups, holds := scheduleRestackGroups(topology, []restackBranchGroup{{branches: branches}})
	var ordered engine.Branches
	for _, group := range groups {
		ordered = append(ordered, group.branches...)
	}
	return ordered, holds
}
