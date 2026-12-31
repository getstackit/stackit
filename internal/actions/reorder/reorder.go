// Package reorder implements the reorder command, which reorders the branches
// between trunk and the current branch and restacks their descendants.
package reorder

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/validation"
	"github.com/getstackit/stackit/internal/editor"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/xslices"
)

// ErrCanceled is returned by an OrderEditor when the user cancels.
var ErrCanceled = errors.New("reorder canceled")

// OrderEditor lets the user interactively choose a new branch order.
// Implementations live in adapters (e.g. the CLI's Bubble Tea reorder view).
type OrderEditor interface {
	// EditOrder receives branches tip-first (trunk is passed only for
	// display) and returns the new tip-first order. It returns
	// ErrCanceled when the user cancels.
	EditOrder(branchesTipFirst []string, trunk string) ([]string, error)
}

// Options configures Action.
type Options struct {
	Order   []string
	Preview func([]string) error
	// Editor is the interactive order editor. When nil, the order is edited
	// as text in $EDITOR instead.
	Editor OrderEditor
}

// Engine lists exactly the engine methods reorder calls: the precondition
// checks, the ownership guard, the stack reads, and the parent rewrite.
type Engine interface {
	validation.GitOperationEngine
	actions.OwnershipEngine
	Trunk() engine.Branch
	Graph(ctx context.Context, strategy engine.SortStrategy) *engine.StackGraph
	ReparentBranchesToParents(ctx context.Context, moves []engine.BranchParentMove, opts engine.ReparentOpts) error
}

// Deps are the collaborators reorder needs. Adapters build them from their own
// runtime state; the action never sees bootstrap types.
type Deps struct {
	Engine Engine
	actions.MutationDeps
}

// Action performs the reorder operation
func Action(ctx context.Context, deps Deps, opts Options) error {
	eng := deps.Engine
	out := deps.Out

	out.Debug("reorder: starting reorder action")

	// Pre-checks using validation chain
	if err := (validation.Chain{
		validation.MustBeOnBranch(ctx, eng),
		validation.MustNotHaveRebaseInProgress(ctx, eng),
		validation.MustNotHaveUncommittedChanges(ctx, eng),
		validation.CurrentBranchMustNotBeTrunk(ctx, eng, "reorder"),
	}).Validate(); err != nil {
		out.Debug("reorder: validation failed: %v", err)
		return err
	}

	currentBranch := eng.CurrentBranch(ctx).Name()
	currentBranchObj := eng.GetBranch(currentBranch)
	out.Debug("reorder: current branch object: name=%s, isTrunk=%v, isTracked=%v",
		currentBranchObj.Name(), currentBranchObj.IsTrunk(), currentBranchObj.IsTracked())

	// Build StackGraph for efficient traversals
	out.Debug("reorder: building stack graph")
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	out.Debug("reorder: stack graph built successfully")

	// Collect branches: get ancestors from trunk to current branch
	out.Debug("reorder: collecting branches from trunk to current branch")
	stack := graph.Downstack(eng.GetBranch(currentBranch), engine.IncludeCurrentBranch)
	out.Debug("reorder: found %d branches in stack (including trunk)", len(stack))
	for i, b := range stack {
		out.Debug("reorder: stack[%d]: name=%s, isTrunk=%v, isTracked=%v",
			i, b.Name(), b.IsTrunk(), b.IsTracked())
	}

	// Filter out trunk and get only tracked branches
	branches := []string{}
	for _, branch := range stack {
		if !branch.IsTrunk() && branch.IsTracked() {
			if err := branch.EnsureCanModify(); err != nil {
				out.Debug("reorder: branch %s cannot be modified: %v", branch.Name(), err)
				return fmt.Errorf("cannot reorder stack: %w", err)
			}
			branches = append(branches, branch.Name())
		} else {
			out.Debug("reorder: skipping branch %s (isTrunk=%v, isTracked=%v)",
				branch.Name(), branch.IsTrunk(), branch.IsTracked())
		}
	}
	if err := actions.EnsureCanModifyNames(ctx, eng, deps.Here, branches...); err != nil {
		return fmt.Errorf("cannot reorder stack: %w", err)
	}
	out.Debug("reorder: filtered to %d reorderable branches: %v", len(branches), branches)

	// Minimum requirements: need at least 2 branches to reorder
	if len(branches) < 2 {
		out.Debug("reorder: insufficient branches for reordering (found %d)", len(branches))
		return fmt.Errorf("need at least 2 branches to reorder. Found %d branch(es)", len(branches))
	}

	// Store original order for comparison (in trunk-to-tip order)
	originalOrder := make([]string, len(branches))
	copy(originalOrder, branches)
	out.Debug("reorder: original order (trunk-to-tip): %v", originalOrder)

	// Get trunk name for TUI display
	trunkName := eng.Trunk().Name()

	// Reverse branches for TUI display (tip first, then down to trunk)
	// This makes the UI more intuitive: top of stack at the top of the list
	displayBranches := make([]string, len(branches))
	copy(displayBranches, branches)
	slices.Reverse(displayBranches)
	out.Debug("reorder: display order (tip-first): %v", displayBranches)

	// Open the interactive editor or $EDITOR to get new order
	var newOrder []string
	switch {
	case len(opts.Order) > 0:
		var err error
		newOrder, err = parseEditorContent(strings.Join(opts.Order, "\n"), originalOrder)
		if err != nil {
			return err
		}
	case opts.Editor != nil:
		out.Debug("reorder: opening interactive editor for reordering")
		var err error
		newOrder, err = opts.Editor.EditOrder(displayBranches, trunkName)
		if err != nil {
			if errors.Is(err, ErrCanceled) {
				out.Debug("reorder: user canceled reorder via TUI")
				out.Info("Reorder canceled.")
				return nil
			}
			out.Debug("reorder: TUI failed: %v", err)
			return fmt.Errorf("TUI failed: %w", err)
		}
		out.Debug("reorder: TUI returned new order (tip-first): %v", newOrder)
		// Reverse back to trunk-to-tip order for parent relationship updates
		slices.Reverse(newOrder)
		out.Debug("reorder: converted to trunk-to-tip order: %v", newOrder)
	default:
		out.Debug("reorder: opening $EDITOR for reordering (no interactive editor)")
		// Create editor content with instructions
		editorContent := buildEditorContent(branches)
		out.Debug("reorder: editor content prepared (%d bytes)", len(editorContent))

		// Open editor
		editedContent, err := editor.Open(editorContent, "stackit-reorder-*.txt")
		if err != nil {
			out.Debug("reorder: failed to open editor: %v", err)
			return fmt.Errorf("failed to open editor: %w", err)
		}
		out.Debug("reorder: editor returned content (%d bytes)", len(editedContent))

		// Parse and validate edited content
		newOrder, err = parseEditorContent(editedContent, originalOrder)
		if err != nil {
			out.Debug("reorder: failed to parse editor content: %v", err)
			return err
		}
		out.Debug("reorder: parsed new order from editor: %v", newOrder)
	}

	if opts.Preview != nil {
		return opts.Preview(newOrder)
	}
	// Check if order actually changed
	out.Debug("reorder: comparing original and new order")
	out.Debug("reorder: original: %v", originalOrder)
	out.Debug("reorder: new:      %v", newOrder)
	if slices.Equal(originalOrder, newOrder) {
		out.Debug("reorder: order unchanged, no action needed")
		out.Info("Branch order unchanged. No action taken.")
		return nil
	}
	out.Debug("reorder: order changed, proceeding with reorder")

	// Snapshot only now: everything above this line is read-only, and an
	// unchanged order returns without mutating anything. Reorder rewrites
	// parent metadata and then restacks, so a conflict partway through needs a
	// rollback point of its own — without one, abort reached for an unrelated
	// command's snapshot.
	deps.Snapshots.Take(ctx, actions.NewSnapshot("reorder"))

	// Update parent relationships
	out.Debug("reorder: updating parent relationships")
	if err := updateParentRelationships(ctx, eng, newOrder, out); err != nil {
		out.Debug("reorder: failed to update parent relationships: %v", err)
		return fmt.Errorf("failed to update parent relationships: %w", err)
	}
	out.Debug("reorder: parent relationships updated successfully")

	// Identify affected branches: find the first branch that moved or changed parent
	out.Debug("reorder: finding first affected branch")
	firstAffectedBranchName := findFirstAffectedBranch(eng, originalOrder, newOrder, out)
	out.Debug("reorder: first affected branch: %s", firstAffectedBranchName)

	// Get all affected branches (first affected and all its descendants)
	out.Debug("reorder: getting all affected branches (including descendants)")
	affectedBranches := graph.Upstack(eng.GetBranch(firstAffectedBranchName), engine.IncludeCurrentBranch)
	out.Debug("reorder: found %d affected branches to restack", len(affectedBranches))
	for i, b := range affectedBranches {
		out.Debug("reorder: affected[%d]: %s", i, b.Name())
	}

	// Restack all affected branches
	out.Debug("reorder: starting restack of affected branches")
	if err := deps.Restack.Restack(ctx, affectedBranches); err != nil {
		out.Debug("reorder: failed to restack branches: %v", err)
		return fmt.Errorf("failed to restack branches: %w", err)
	}
	out.Debug("reorder: restack completed successfully")

	out.Info("Reordered and restacked branches.")
	out.Debug("reorder: reorder action completed successfully")
	return nil
}

// buildEditorContent creates the initial editor content with instructions
func buildEditorContent(branches []string) string {
	var sb strings.Builder
	sb.WriteString("# Reorder branches by moving lines up or down.\n")
	sb.WriteString("# Lines starting with '#' are ignored.\n")
	sb.WriteString("# Do not add or remove branches.\n")
	sb.WriteString("# Save and close to apply changes.\n")
	sb.WriteString("#\n")
	for _, branch := range branches {
		sb.WriteString(branch)
		sb.WriteString("\n")
	}
	return sb.String()
}

// parseEditorContent parses the edited content and validates it
func parseEditorContent(content string, originalBranches []string) ([]string, error) {
	lines := strings.Split(content, "\n")
	branches := []string{}

	// Create a set of original branches for validation
	originalSet := xslices.Set(originalBranches)

	// Parse lines, ignoring comments and empty lines
	for _, line := range lines {
		line = strings.TrimSpace(line)
		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		branches = append(branches, line)
	}

	// Validate: check for duplicates
	seen := make(map[string]bool)
	for _, branch := range branches {
		if seen[branch] {
			return nil, fmt.Errorf("duplicate branch found: %s", branch)
		}
		seen[branch] = true
	}

	// Validate: check that all original branches are present
	for _, original := range originalBranches {
		if !seen[original] {
			return nil, fmt.Errorf("branch %s was removed. Use 'stackit delete' to remove branches", original)
		}
	}

	// Validate: check that no new branches were added
	if len(branches) != len(originalBranches) {
		return nil, fmt.Errorf("number of branches changed. Expected %d, got %d", len(originalBranches), len(branches))
	}

	// Validate: check that all branches are valid (exist in original set)
	for _, branch := range branches {
		if !originalSet[branch] {
			return nil, fmt.Errorf("unknown branch: %s", branch)
		}
	}

	return branches, nil
}

// updateParentRelationships updates the parent of each branch in the new order
func updateParentRelationships(ctx context.Context, eng Engine, newOrder []string, out output.Output) error {
	out.Debug("reorder: updateParentRelationships: processing %d branches", len(newOrder))

	// Set parent of first branch to trunk, then chain each subsequent branch
	trunk := eng.Trunk()
	out.Debug("reorder: updateParentRelationships: trunk is %s", trunk.Name())

	moves := make([]engine.BranchParentMove, len(newOrder))
	for i, branchName := range newOrder {
		parentName := trunk.Name()
		if i > 0 {
			parentName = newOrder[i-1]
		}
		out.Debug("reorder: updateParentRelationships: setting parent of %s to %s",
			branchName, parentName)
		moves[i] = engine.BranchParentMove{Branch: branchName, NewParent: parentName}
	}

	if err := eng.ReparentBranchesToParents(ctx, moves, engine.ReparentOpts{}); err != nil {
		return fmt.Errorf("failed to update reordered parent relationships: %w", err)
	}

	out.Debug("reorder: updateParentRelationships: all parent relationships updated")
	return nil
}

// findFirstAffectedBranch finds the first branch that moved or changed parent
func findFirstAffectedBranch(eng Engine, originalOrder, newOrder []string, out output.Output) string {
	out.Debug("reorder: findFirstAffectedBranch: comparing %d branches", len(newOrder))

	trunk := eng.Trunk().Name()
	out.Debug("reorder: findFirstAffectedBranch: trunk is %s", trunk)

	// Create a map of original positions
	originalPos := make(map[string]int)
	for i, branch := range originalOrder {
		originalPos[branch] = i
	}
	out.Debug("reorder: findFirstAffectedBranch: original positions: %v", originalPos)

	// Find the first branch that moved or has a different parent
	for i, branch := range newOrder {
		out.Debug("reorder: findFirstAffectedBranch: checking branch %s at new position %d (was at %d)",
			branch, i, originalPos[branch])

		// Check if position changed
		if originalPos[branch] != i {
			out.Debug("reorder: findFirstAffectedBranch: %s moved from position %d to %d",
				branch, originalPos[branch], i)
			return branch
		}

		// Check if parent changed
		var expectedParent string
		if i == 0 {
			expectedParent = trunk
		} else {
			expectedParent = newOrder[i-1]
		}

		branchObj := eng.GetBranch(branch)
		currentParent := branchObj.Parent()
		currentParentName := ""
		if currentParent == nil {
			currentParentName = trunk
		} else {
			currentParentName = currentParent.Name()
		}

		out.Debug("reorder: findFirstAffectedBranch: %s current parent=%s, expected parent=%s",
			branch, currentParentName, expectedParent)

		if currentParentName != expectedParent {
			out.Debug("reorder: findFirstAffectedBranch: %s has different parent (current=%s, expected=%s)",
				branch, currentParentName, expectedParent)
			return branch
		}
	}

	// Fallback: return first branch if no changes detected (shouldn't happen)
	out.Debug("reorder: findFirstAffectedBranch: no specific affected branch found, using fallback")
	if len(newOrder) > 0 {
		out.Debug("reorder: findFirstAffectedBranch: returning first branch as fallback: %s", newOrder[0])
		return newOrder[0]
	}
	out.Debug("reorder: findFirstAffectedBranch: no branches to return")
	return ""
}
