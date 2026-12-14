package scope

import (
	"context"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/actions/handler"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/output"
)

// Options contains options for the scope command
type Options struct {
	Scope string
	Unset bool
	Show  bool
}

// Engine lists exactly the engine methods scope calls.
type Engine interface {
	actions.MetadataPushEngine
	engine.BranchLookup
	CurrentBranch(ctx context.Context) *engine.Branch
	Trunk() engine.Branch
	GetScope(branch engine.Branch) engine.Scope
	SetScopeAndMarkForUpdate(ctx context.Context, branch engine.Branch, scope engine.Scope) error
	RenameBranch(ctx context.Context, oldBranch, newBranch engine.Branch) error
}

// Deps are the collaborators scope needs. Adapters build them from their own
// runtime state; the action never sees bootstrap types.
type Deps struct {
	Engine Engine
	Out    output.Output
}

// Action implements the stackit scope command
func Action(ctx context.Context, deps Deps, opts Options, prompt handler.Confirmer) error {
	eng, out := deps.Engine, deps.Out

	// Get current branch
	currentBranch := ""
	if cb := eng.CurrentBranch(ctx); cb != nil {
		currentBranch = cb.Name()
	}
	isOnTrunk := currentBranch == eng.Trunk().Name() || currentBranch == ""

	// Handle Show
	if opts.Show {
		if isOnTrunk {
			return errors.ErrNotOnBranch
		}
		currentBranchObj := eng.GetBranch(currentBranch)
		explicitScope := currentBranchObj.ExplicitScope()
		resolvedScope := eng.GetScope(currentBranchObj)

		switch {
		case !explicitScope.IsEmpty():
			if explicitScope.IsNone() {
				out.Info("Branch %s has scope inheritance DISABLED (explicitly set to '%s').", output.BranchName(currentBranch), explicitScope.String())
			} else {
				out.Info("Branch %s has explicit scope: %s", output.BranchName(currentBranch), output.Dim(explicitScope.String()))
			}
		case !resolvedScope.IsEmpty():
			out.Info("Branch %s inherits scope: %s", output.BranchName(currentBranch), output.Dim(resolvedScope.String()))
		default:
			out.Info("Branch %s has no scope set.", output.BranchName(currentBranch))
		}
		return nil
	}

	// Handle Unset
	if opts.Unset {
		if isOnTrunk {
			return errors.New("cannot unset scope on trunk")
		}
		if err := eng.SetScopeAndMarkForUpdate(ctx, eng.GetBranch(currentBranch), engine.Empty()); err != nil {
			return fmt.Errorf("failed to unset scope: %w", err)
		}
		out.Info("Unset explicit scope for branch %s. It will now inherit from its parent.", output.BranchName(currentBranch))
		// PR body update flag already set atomically inside SetScopeAndMarkForUpdate.
		if err := actions.PushMetadataOnly(ctx, out, eng, []string{currentBranch}); err != nil {
			out.Debug("Failed to push metadata changes: %v", err)
		}
		return nil
	}

	// If no scope provided and not show/unset, we don't know what to do
	if opts.Scope == "" {
		return errors.New("no scope name provided")
	}

	// Cannot set scope on trunk
	if isOnTrunk {
		return errors.New("cannot set scope on trunk")
	}

	// Update the current branch's scope and mark for PR body update in one transaction.
	currentBranchObj := eng.GetBranch(currentBranch)
	oldScope := eng.GetScope(currentBranchObj)
	newScope := engine.NewScope(opts.Scope)
	if err := eng.SetScopeAndMarkForUpdate(ctx, eng.GetBranch(currentBranch), newScope); err != nil {
		return fmt.Errorf("failed to set scope: %w", err)
	}

	if newScope.IsNone() {
		out.Info("Disabled scope for branch %s (breaks inheritance).", output.BranchName(currentBranch))
	} else {
		out.Info("Set scope for branch %s to: %s", output.BranchName(currentBranch), output.Dim(opts.Scope))

		// Rename prompt - only if scope changed and branch name contains old scope
		if oldScope.IsDefined() && !oldScope.Equal(newScope) && strings.Contains(currentBranch, oldScope.String()) &&
			confirmRename(out, prompt, oldScope.String(), opts.Scope) {
			newName := strings.Replace(currentBranch, oldScope.String(), opts.Scope, 1)
			if err := eng.RenameBranch(ctx, currentBranchObj, eng.GetBranch(newName)); err != nil {
				out.Info("Warning: failed to rename branch: %v", err)
			} else {
				out.Info("Renamed branch %s to %s.", output.BranchName(currentBranch), output.CurrentBranch(newName))
			}
		}
	}

	// PR body update flag already set atomically inside SetScopeAndMarkForUpdate.
	// Push metadata refs (fast git operation).
	if err := actions.PushMetadataOnly(ctx, out, eng, []string{currentBranch}); err != nil {
		out.Debug("Failed to push metadata changes: %v", err)
	}

	return nil
}

func confirmRename(out output.Output, prompt handler.Confirmer, oldScope, newScope string) bool {
	message := fmt.Sprintf("Branch name contains '%s', but its scope is now '%s'.", oldScope, newScope)
	if prompt == nil {
		out.Info("%s Use interactive mode to rename.", message)
		return false
	}
	confirmed, err := prompt.Confirm(message+" Would you like to rename the branch?", true)
	return err == nil && confirmed
}
