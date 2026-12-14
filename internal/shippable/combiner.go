package shippable

import (
	"context"
	"fmt"

	"github.com/getstackit/stackit/internal/actions/merge"
	"github.com/getstackit/stackit/internal/actions/stackview"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
)

// Combiner analyzes whether multiple stacks can be merged together.
type Combiner struct {
	eng       engine.Engine
	output    output.Output
	validator *merge.LocalCIValidator
}

// NewCombiner creates a new stack combiner.
func NewCombiner(eng engine.Engine, cfg config.Configurer, out output.Output) *Combiner {
	return &Combiner{
		eng:       eng,
		output:    out,
		validator: merge.NewLocalCIValidator(cfg, out),
	}
}

// CheckCombinationOptions configures how combination checking is performed.
type CheckCombinationOptions struct {
	// RunLocalCI determines whether to run local CI validation after merge.
	RunLocalCI bool
}

// CheckCombination checks if the given stacks can be merged together.
// It creates a temporary worktree, attempts to merge all stacks, and optionally
// runs local CI to verify the combined code compiles/passes tests.
func (c *Combiner) CheckCombination(ctx context.Context, stacks []Stack, opts CheckCombinationOptions) (*CombinationResult, error) {
	if len(stacks) == 0 {
		return &CombinationResult{
			Combinable:    true,
			WorkingStacks: nil,
		}, nil
	}

	// Convert shippable.Stack to stackview.StackInfo for the worktree executor
	multiStacks := make([]stackview.StackInfo, len(stacks))
	for i, s := range stacks {
		multiStacks[i] = s.Stack
	}

	// Create worktree executor and attempt merge
	executor := merge.NewMultiStackWorktreeExecutor(c.eng, c.output)
	result, err := executor.ExecuteInWorktree(ctx, multiStacks)
	if err != nil {
		return nil, fmt.Errorf("failed to execute merge in worktree: %w", err)
	}
	defer result.Cleanup()

	// Build the combination result
	combResult := &CombinationResult{
		WorkingStacks:     make([]Stack, 0, len(result.MergedStacks)),
		ConflictingStacks: make([]ExcludedStack, 0, len(result.ConflictStacks)),
	}

	// Map merged stacks back to shippable.Stack
	mergedRoots := make(map[string]bool)
	for _, ms := range result.MergedStacks {
		mergedRoots[ms.RootBranch] = true
	}

	for _, s := range stacks {
		if mergedRoots[s.RootBranch()] {
			combResult.WorkingStacks = append(combResult.WorkingStacks, s)
		} else {
			combResult.ConflictingStacks = append(combResult.ConflictingStacks, ExcludedStack{
				Stack:  s,
				Reason: ReasonMergeConflict,
			})
		}
	}

	combResult.Combinable = len(combResult.ConflictingStacks) == 0

	// Optionally run local CI
	if opts.RunLocalCI && c.validator.IsConfigured() && len(combResult.WorkingStacks) > 0 {
		err := c.validator.Validate(ctx, result.WorktreePath)
		combResult.LocalCIPassed = new(err == nil)
		if err != nil {
			combResult.LocalCIError = err
			combResult.Combinable = false
		}
	}

	return combResult, nil
}
