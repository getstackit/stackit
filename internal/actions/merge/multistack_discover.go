package merge

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/actions/stackview"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
)

// SelectMultiStacks selects stacks for consolidation. An empty root list
// selects all eligible stacks and reports any dependent worktrees it skips.
// An explicit list must be eligible in full.
func SelectMultiStacks(ctx context.Context, eng engine.StackView, out output.Output, roots []string) (MultiStacks, error) {
	topology := eng.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	stacks, err := topology.SelectStacks(roots)
	if err != nil {
		return nil, err
	}
	if len(stacks) == 0 {
		return nil, errors.New("no independent stacks found rooted at trunk")
	}

	// A --from anchor inherits its source commits even when its source
	// stack was not selected. A matching remote tip cannot make it safe.
	eligible := make(engine.Stacks, 0, len(stacks))
	for _, stack := range stacks {
		root := stack.Root().Name
		if base := topology.WorktreeDependency(root); base != "" {
			advice := fmt.Sprintf("Land %s first, then restack and submit against %s", base, topology.TrunkName())
			if len(roots) > 0 {
				return nil, fmt.Errorf("worktree %s depends on %s. %s", root, base, advice)
			}
			out.Warn("Skipping worktree %s because it depends on %s. %s", root, base, advice)
			continue
		}
		eligible = append(eligible, stack)
	}
	if len(eligible) == 0 {
		return nil, errors.New("no eligible stacks to combine")
	}

	return stackview.DescribeStacks(eligible), nil
}
