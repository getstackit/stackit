package engine

import (
	"context"
	"fmt"
)

// PreparedRestack binds the decisions of one plan to the commits produced
// by replaying it. Only its originating engine can apply it. A zero value
// cannot authorize any writes.
type PreparedRestack struct {
	owner *engineImpl
	steps map[string]preparedStep
}

type preparedStep struct {
	item           RestackPlanItem
	expectedTip    string
	expectedParent string
	rerereResolved int
}

// PrepareRestack returns executable steps and a separate diagnostic report.
// Conflict-free stacks remain usable if another stack conflicts. A system
// failure invalidates the entire preparation.
func (e *engineImpl) PrepareRestack(ctx context.Context, plan *RestackPlan, opts ValidateRebasesOpts) (PreparedRestack, *RebaseValidation, error) {
	if plan == nil || plan.owner != e {
		return PreparedRestack{}, nil, fmt.Errorf("restack plan does not belong to this engine")
	}
	// Capture the plan before invoking caller-supplied progress callbacks.
	source := *plan
	// A parent replayed in this batch resolves to its newly produced tip.
	// All other inputs must stay at the commit selected by the planner,
	// even if a branch name is moved before the replay begins.
	specs := source.Specs()
	for i, spec := range specs {
		item := source.items[spec.Branch]
		parent, planned := source.items[item.NewParent]
		switch {
		case planned && parent.Action == RestackPlanApplyValidated:
			continue
		case parent.TargetRev != "":
			specs[i].fixedParent = parent.TargetRev
		default:
			specs[i].fixedParent = item.ParentRev
		}
	}
	report, err := e.ValidateRebases(ctx, specs, opts)
	if err != nil {
		return PreparedRestack{}, nil, err
	}
	for _, f := range report.Failed {
		if f.ErrorType == ValidationErrorSystem {
			return PreparedRestack{}, nil, fmt.Errorf("validation failed for %s: %s", f.Branch, f.ErrorMessage)
		}
	}

	steps := make(map[string]preparedStep, len(source.items))
	for name, item := range source.items {
		switch item.Action {
		case RestackPlanSkip:
			continue
		case RestackPlanApplyValidated:
			item.TargetRev = report.NewSHAs[name]
			if item.TargetRev == "" {
				continue // Conflicted or blocked. There is no executable step.
			}
			if report.originalTips[name] != source.tips[name] {
				return PreparedRestack{}, nil, fmt.Errorf("branch %s changed since restack planning", name)
			}
			if parent := report.NewSHAs[item.NewParent]; parent != "" {
				item.ParentRev = parent
			} else if parent := source.items[item.NewParent]; parent.TargetRev != "" {
				item.ParentRev = parent.TargetRev
			}
		}
		if source.tips[name] == "" || item.ParentRev == "" || (item.Action != RestackPlanApplyMetadataRefresh && item.TargetRev == "") {
			return PreparedRestack{}, nil, fmt.Errorf("incomplete restack step for %s", name)
		}
		steps[name] = preparedStep{
			item: item, expectedTip: source.tips[name],
			expectedParent: source.tips[item.NewParent], rerereResolved: report.RerereResolved[name],
		}
	}
	return PreparedRestack{owner: e, steps: steps}, report, nil
}

// ApplyRestack accepts a subset so the executor can hold conflicted stacks.
// Check the complete selection before any branch moves.
func (e *engineImpl) ApplyRestack(ctx context.Context, branches Branches, prepared PreparedRestack, opts RestackOpts) (RestackBatchResult, error) {
	if prepared.owner != e {
		return RestackBatchResult{}, fmt.Errorf("prepared restack does not belong to this engine")
	}
	// Resolve a private selection so a progress callback cannot replace a
	// later branch after this check or supply another engine's branch reader.
	selected := make(Branches, 0, len(branches))
	seen := make(BranchNameSet, len(branches))
	for _, branch := range branches {
		name := branch.Name()
		step, ok := prepared.steps[name]
		if !ok || seen[name] {
			return RestackBatchResult{}, fmt.Errorf("invalid or repeated restack step for %s", name)
		}
		parent := step.item.NewParent
		if parentStep, moves := prepared.steps[parent]; moves && parentStep.item.TargetRev != "" && !seen[parent] {
			return RestackBatchResult{}, fmt.Errorf("restack of %s requires %s first", name, parent)
		}
		seen[name] = true
		selected = append(selected, e.GetBranch(name))
	}
	return e.restackBranches(ctx, selected, &prepared, opts.Progress)
}
