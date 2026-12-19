// Package pluck provides functionality for extracting a single branch from a stack.
package pluck

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/validation"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// Engine lists exactly the engine methods pluck calls.
type Engine interface {
	validation.BranchValidationEngine
	actions.OwnershipEngine
	Trunk() engine.Branch
	IsTrunk(branch engine.Branch) bool
	Graph(ctx context.Context, strategy engine.SortStrategy) *engine.StackGraph
	GetAllCommits(ctx context.Context, branch engine.Branch) (git.Commits, error)
	BatchRevisions(ctx context.Context, branches engine.Branches) engine.RevisionMap
	GetDivergencePoint(ctx context.Context, branchName string) (string, error)
	BatchDivergencePoints(ctx context.Context, branches engine.Branches) engine.RevisionMap
	ValidateRebases(ctx context.Context, specs []engine.RebaseSpec, opts engine.ValidateRebasesOpts) (*engine.RebaseValidation, error)
	ReparentBranchesToParents(ctx context.Context, moves []engine.BranchParentMove, opts engine.ReparentOpts) error
	AssignBranchesToNewStack(ctx context.Context, root engine.Branch, branches engine.Branches) (string, error)
}

// Options contains options for the pluck command
type Options struct {
	Source      string // Branch to pluck (defaults to current branch)
	Onto        string // Branch to pluck onto
	SkipConfirm bool   // Skip confirmation prompt (--yes flag)
}

// Deps are the collaborators pluck needs. Adapters build them from their own
// runtime state; the action never sees bootstrap types.
type Deps struct {
	Engine Engine
	Log    output.Logger
	actions.MutationDeps
}

// Preview contains information about the planned pluck for confirmation
type Preview struct {
	SourceBranch   string   // Branch being plucked
	OldParent      string   // Current parent of source
	NewParent      string   // Target parent for source
	Children       []string // Direct children that will be reparented
	ChildNewParent string   // Where children will be reparented (grandparent)
	Commits        []string // Commit subjects on the source branch
}

// Action performs the pluck operation.
// Pluck extracts a single branch from its current position and moves it to a new parent.
// Unlike move, pluck does NOT bring descendants along - they are reparented to the
// grandparent (the plucked branch's former parent).
func Action(ctx context.Context, deps Deps, opts Options, confirm func(Preview) (bool, error)) error {
	eng, out := deps.Engine, deps.Out

	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)

	// Default source to current branch
	source := opts.Source
	if source == "" {
		currentBranch := eng.CurrentBranch(ctx)
		if currentBranch == nil {
			return errors.New("not on a branch and no source branch specified")
		}
		source = currentBranch.Name()
	}

	// Validate source branch
	if err := validation.ValidateSourceBranch(eng, source, "pluck"); err != nil {
		return err
	}

	// Validate target branch
	onto := opts.Onto
	if err := validation.ValidateTargetBranch(eng, source, onto, "pluck"); err != nil {
		return err
	}

	sourceBranch := eng.GetBranch(source)
	ontoBranch := eng.GetBranch(onto)

	// Cycle detection: ensure onto is not a descendant of source
	if graph.IsDescendant(sourceBranch, ontoBranch) {
		return fmt.Errorf("cannot pluck %s onto its own descendant %s", source, onto)
	}

	// Get source's direct children (they will be reparented to grandparent)
	children := graph.ChildBranches(sourceBranch)
	if err := actions.EnsureCanModify(ctx, eng, deps.Here, append(engine.BranchesOf(sourceBranch, ontoBranch), children...)...); err != nil {
		return err
	}

	// Take snapshot before modifying the repository, but after every check that
	// can reject the pluck, so a refusal leaves the undo stack untouched rather
	// than evicting a real recovery point with a no-op entry.
	snapshotOpts := actions.NewSnapshot("pluck",
		actions.WithFlagValue("--source", opts.Source),
		actions.WithFlagValue("--onto", opts.Onto),
	)
	deps.Snapshots.Take(ctx, snapshotOpts)

	// Get current parent (grandparent for children)
	oldParent := sourceBranch.Parent()
	oldParentName := ""
	grandparentBranch := eng.Trunk()
	if oldParent == nil {
		oldParentName = eng.Trunk().Name()
	} else {
		oldParentName = oldParent.Name()
		grandparentBranch = *oldParent
	}

	// Prompt for confirmation in interactive mode
	if confirm != nil && !opts.SkipConfirm {
		commitsData, err := eng.GetAllCommits(ctx, sourceBranch)
		if err != nil {
			return fmt.Errorf("failed to read commits for %s: %w", source, err)
		}
		commits := commitsData.Subjects()

		preview := Preview{
			SourceBranch:   source,
			OldParent:      oldParentName,
			NewParent:      onto,
			Children:       children.Names(),
			ChildNewParent: oldParentName,
			Commits:        commits,
		}

		confirmed, err := confirm(preview)
		if err != nil {
			return fmt.Errorf("failed to prompt for confirmation: %w", err)
		}
		if !confirmed {
			out.Info("Pluck canceled.")
			return nil
		}
	}

	// Build rebase specs for validation
	// Order matters: children first (they depend on grandparent), then source
	rebaseSpecs := make([]engine.RebaseSpec, 0, len(children)+1)

	// Get revisions needed for rebase specs in a single batched call instead
	// of one git process per branch.
	grandparentName := grandparentBranch.Name()
	revisions := eng.BatchRevisions(ctx, engine.BranchesOf(ontoBranch, grandparentBranch, sourceBranch))

	ontoRev, ok := revisions.Rev(onto)
	if !ok {
		return fmt.Errorf("failed to get revision for %s", onto)
	}

	grandparentRev, ok := revisions.Rev(grandparentName)
	if !ok {
		return fmt.Errorf("failed to get revision for %s", grandparentName)
	}

	sourceRev, ok := revisions.Rev(source)
	if !ok {
		return fmt.Errorf("failed to get revision for %s", source)
	}

	// Capture old divergence point for source branch, falling back to the
	// grandparent's revision (source's old parent) when unavailable.
	sourceOldParentRev, divErr := eng.GetDivergencePoint(ctx, source)
	if divErr != nil || sourceOldParentRev == "" {
		sourceOldParentRev = grandparentRev
	}

	// Children: rebase onto grandparent (source's old parent)
	childDivPoints := eng.BatchDivergencePoints(ctx, children)
	for _, child := range children {
		// Get the old upstream (divergence point)
		childOldUpstream, ok := childDivPoints.Rev(child.Name())
		if !ok || childOldUpstream == "" {
			// Fallback to source revision if unavailable
			childOldUpstream = sourceRev
		}

		rebaseSpecs = append(rebaseSpecs, engine.RebaseSpec{
			Branch:      child.Name(),
			NewParent:   grandparentRev,
			OldUpstream: childOldUpstream,
		})
	}

	// Source: rebase onto new parent
	rebaseSpecs = append(rebaseSpecs, engine.RebaseSpec{
		Branch:      source,
		NewParent:   ontoRev,
		OldUpstream: sourceOldParentRev,
	})

	// Validate rebases before modifying any state
	validation, err := eng.ValidateRebases(ctx, rebaseSpecs, engine.ValidateRebasesOpts{})
	if err != nil {
		return fmt.Errorf("failed to validate rebases: %w", err)
	}
	if !validation.Success {
		errorMsg := validation.ErrorMessage
		if len(validation.ConflictingFiles) > 0 {
			deps.Log.Debug("conflict detected during pluck validation branch=%v files=%v", validation.FailedBranch, validation.ConflictingFiles)
		}
		return fmt.Errorf("pluck would cause conflicts: %s on branch %s", errorMsg, validation.FailedBranch)
	}

	// Steps 1 and 2 both change parents, and they are applied as a single
	// batch. Reparenting the children and then moving the source passes
	// through an intermediate shape where the grandparent holds both the
	// source and its former children — a fork the linear-stack validator
	// rejects even when the completed transformation is a valid chain.
	moves := make([]engine.BranchParentMove, 0, len(children)+1)
	for _, child := range children {
		moves = append(moves, engine.BranchParentMove{Branch: child.Name(), NewParent: grandparentBranch.Name()})
	}
	moves = append(moves, engine.BranchParentMove{Branch: source, NewParent: onto})

	if err := eng.ReparentBranchesToParents(ctx, moves, engine.ReparentOpts{}); err != nil {
		return fmt.Errorf("failed to set parent: %w", err)
	}

	// Step 1: children are now on the grandparent.
	for _, child := range children {
		out.Info("Reparented %s from %s to %s.",
			output.BranchName(child.Name()),
			output.BranchName(source),
			output.BranchName(grandparentBranch.Name()))
	}

	// Step 2: the source is now on its new parent.
	if eng.IsTrunk(ontoBranch) {
		if _, err := eng.AssignBranchesToNewStack(ctx, sourceBranch, engine.BranchesOf(sourceBranch)); err != nil {
			out.Warn("Failed to update stack ID for %s: %v", source, err)
		}
	}

	out.Info("Plucked %s from %s to %s.",
		output.CurrentBranch(source),
		output.BranchName(oldParentName),
		output.BranchName(onto))

	// Step 3: Restack all affected branches

	// Rebuild graph after parent changes
	graph = eng.Graph(ctx, engine.SortStrategyAlphabetical)

	// Collect all branches that need restacking:
	// 1. The children (now on grandparent) and their descendants
	// 2. The source branch (now on new parent)
	branchesToRestack := engine.Branches{}

	for _, child := range children {
		childBranch := eng.GetBranch(child.Name())
		childDescendants := graph.Upstack(childBranch, engine.IncludeCurrentBranch)
		branchesToRestack = branchesToRestack.Concat(childDescendants)
	}

	// Add source branch
	sourceBranch = eng.GetBranch(source)
	branchesToRestack = branchesToRestack.Append(sourceBranch)

	if err := deps.Restack.Restack(ctx, branchesToRestack); err != nil {
		return fmt.Errorf("failed to restack branches: %w", err)
	}

	return nil
}

// InvalidOntoTargets returns the branches source cannot be plucked onto:
// source itself and all of its descendants.
func InvalidOntoTargets(ctx context.Context, eng engine.StackView, source string) map[string]bool {
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	descendants := graph.Upstack(eng.GetBranch(source), engine.IncludeCurrentBranch)
	excluded := make(map[string]bool, len(descendants))
	for _, d := range descendants {
		excluded[d.Name()] = true
	}
	return excluded
}
