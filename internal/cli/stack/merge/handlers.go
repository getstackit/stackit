package merge

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/getstackit/stackit/internal/term"

	mergeAction "github.com/getstackit/stackit/internal/actions/merge"
	sterrors "github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	mergeComponent "github.com/getstackit/stackit/internal/tui/components/merge"
	"github.com/getstackit/stackit/internal/tui/style"
	"github.com/getstackit/stackit/internal/xslices"
)

// NewMergeUI creates a runner and handler pair for merge operations.
// The runner manages terminal state; the handler processes events.
// Caller must defer runner.Cleanup() to restore terminal on exit.
func NewMergeUI(out output.Output, logger output.Logger) (*tui.Runner, mergeAction.EventHandler) {
	if term.IsInteractive() {
		model := mergeComponent.NewModel()
		runner := tui.NewRunner(model, out, logger)
		return runner, NewInteractiveMergeEventHandler(runner, out)
	}
	return nil, NewSimpleMergeEventHandler(out)
}

// SimpleMergeEventHandler provides plain text output for merge operations
type SimpleMergeEventHandler struct {
	out output.Output
	mu  sync.Mutex
}

// NewSimpleMergeEventHandler creates a new SimpleMergeEventHandler
func NewSimpleMergeEventHandler(out output.Output) *SimpleMergeEventHandler {
	return &SimpleMergeEventHandler{out: out}
}

// Start implements EventHandler.
func (h *SimpleMergeEventHandler) Start(_ *mergeAction.Plan) {}

// EmitEvent implements EventHandler.
func (h *SimpleMergeEventHandler) EmitEvent(event mergeAction.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	switch event.Type {
	case mergeAction.EventStarted:
		if event.Message != "" {
			h.out.Info("Starting: %s", event.Message)
		}
	case mergeAction.EventFailed:
		if event.Error != nil {
			h.out.Error("Step failed: %v", event.Error)
		}
	case mergeAction.EventWaiting:
		// Only report every 30 seconds to avoid spam
		if int(event.Elapsed.Seconds())%30 == 0 {
			h.out.Info("  ... still waiting (%v elapsed)", event.Elapsed.Round(time.Second))
		}
	case mergeAction.EventProgress:
		// Estimated duration updates are not shown in simple mode
	case mergeAction.EventCompleted:
		// Simple completion, not shown
	}
}

// Complete implements EventHandler.
func (h *SimpleMergeEventHandler) Complete(result *mergeAction.ConsolidationResult) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if result != nil {
		h.out.Info("✅ Created consolidation PR #%d: %s",
			result.PRNumber,
			result.PRURL)
	}
}

// Pause implements optional pauser interface. No-op for non-TTY handler.
func (h *SimpleMergeEventHandler) Pause() {}

// Resume implements optional pauser interface. No-op for non-TTY handler.
func (h *SimpleMergeEventHandler) Resume() {}

// InteractiveMergeEventHandler provides a TUI for merge operations using runner.Send()
type InteractiveMergeEventHandler struct {
	runner *tui.Runner
	out    output.Output
	mu     sync.Mutex
	plan   *mergeAction.Plan
}

// NewInteractiveMergeEventHandler creates a new InteractiveMergeEventHandler
func NewInteractiveMergeEventHandler(runner *tui.Runner, out output.Output) *InteractiveMergeEventHandler {
	return &InteractiveMergeEventHandler{
		runner: runner,
		out:    out,
	}
}

// Start implements EventHandler.
func (h *InteractiveMergeEventHandler) Start(plan *mergeAction.Plan) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Only take over the terminal once an actual merge starts. Previews and
	// multi-stack operations use ordinary output throughout.
	h.runner.Start()
	h.plan = plan

	// Calculate groups for the TUI
	groups := CalculateGroups(plan)
	stepDescriptions := make([]string, len(plan.Steps))
	for i, step := range plan.Steps {
		stepDescriptions[i] = step.Description
	}

	// Convert to TUI component groups
	componentGroups := make([]mergeComponent.Group, len(groups))
	for i, g := range groups {
		componentGroups[i] = mergeComponent.Group{
			Label:       g.Label,
			StepIndices: g.StepIndices,
		}
	}

	// Send plan to the TUI
	h.runner.Send(mergeComponent.PlanLoadedMsg{
		Groups:           componentGroups,
		StepDescriptions: stepDescriptions,
	})
}

// EmitEvent implements EventHandler.
func (h *InteractiveMergeEventHandler) EmitEvent(event mergeAction.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	switch event.Type {
	case mergeAction.EventStarted:
		h.runner.Send(mergeComponent.StepStartMsg{
			StepIndex: event.StepIndex,
		})
	case mergeAction.EventCompleted:
		h.runner.Send(mergeComponent.StepCompleteMsg{
			StepIndex: event.StepIndex,
		})
	case mergeAction.EventFailed:
		h.runner.Send(mergeComponent.StepFailedMsg{
			StepIndex: event.StepIndex,
			Error:     event.Error,
		})
	case mergeAction.EventWaiting:
		h.runner.Send(mergeComponent.StepWaitingMsg{
			StepIndex: event.StepIndex,
			Elapsed:   event.Elapsed,
			Timeout:   event.Timeout,
			Checks:    event.Checks,
		})
	case mergeAction.EventProgress:
		if event.EstimatedDuration > 0 {
			h.runner.Send(mergeComponent.EstimatedDurationMsg(event.EstimatedDuration))
		}
	}
}

// Complete implements EventHandler.
func (h *InteractiveMergeEventHandler) Complete(result *mergeAction.ConsolidationResult) {
	h.mu.Lock()
	defer h.mu.Unlock()

	summary := ""
	if result != nil {
		summary = fmt.Sprintf("✅ Created consolidation PR #%d: %s",
			result.PRNumber,
			result.PRURL)
	}

	h.runner.Send(mergeComponent.CompleteMsg{Summary: summary})
}

// Pause implements optional pauser interface. Releases the terminal for prompts.
func (h *InteractiveMergeEventHandler) Pause() { h.runner.Pause() }

// Resume implements optional pauser interface. Restores the TUI after prompts.
func (h *InteractiveMergeEventHandler) Resume() { h.runner.Resume() }

// IsInteractive implements InteractiveHandler. Returns true for TTY handler.
func (h *InteractiveMergeEventHandler) IsInteractive() bool {
	return true
}

// PromptMergeType implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptMergeType(canMergeThisBranch bool, availableScopes []string, availableStacks []mergeAction.MultiStackInfo) (mergeAction.MergeType, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	var options []tui.SelectOption

	// Only show "This branch" if we're on a non-trunk branch
	if canMergeThisBranch {
		options = append(options, tui.SelectOption{
			Label: "🌿 This branch — Merge the current branch and its stack", Value: "this",
		})
	}
	if len(availableScopes) > 0 {
		options = append(options, tui.SelectOption{
			Label: "🏷️ Select a scope — Merge all branches in a specific scope", Value: "scope",
		})
	}
	if len(availableStacks) > 0 {
		options = append(options, tui.SelectOption{
			Label: "📚 Select stack(s) — Merge one or more stacks (multi-select)", Value: "stack",
		})
	}

	// If no options available, return an error
	if len(options) == 0 {
		return "", errors.New("no merge options available: no stacks or scopes found")
	}

	selected, err := tui.PromptSelect("What would you like to merge?", options, 0)
	if err != nil {
		return "", err
	}

	switch selected {
	case "this":
		return mergeAction.MergeTypeThis, nil
	case "scope":
		return mergeAction.MergeTypeScope, nil
	case "stack":
		return mergeAction.MergeTypeStacks, nil
	default:
		return mergeAction.MergeTypeThis, nil
	}
}

// PromptScope implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptScope(availableScopes []string) (string, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	if len(availableScopes) == 0 {
		return "", errors.New("no branches with scopes found")
	}

	options := make([]tui.SelectOption, len(availableScopes), len(availableScopes)+1)
	for i, s := range availableScopes {
		options[i] = tui.SelectOption{Label: s, Value: s}
	}

	options = append(options, tui.SelectOption{Label: "Back to merge targets"})
	scope, err := tui.PromptSelect("Select scope to merge", options, 0)
	if err == nil && scope == "" {
		return "", sterrors.ErrBack
	}
	return scope, err
}

// PromptStacks implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptStacks(availableStacks []mergeAction.MultiStackInfo) ([]string, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	if len(availableStacks) == 0 {
		return nil, errors.New("no stacks found rooted at trunk")
	}

	// If only one stack, return it directly
	if len(availableStacks) == 1 {
		return []string{availableStacks[0].RootBranch}, nil
	}

	roots := make([]string, len(availableStacks))
	for i, stack := range availableStacks {
		roots[i] = stack.RootBranch
	}
	names := style.NewBranchNameResolver(roots...)
	labels := make([]string, len(roots))
	counts := make([]int, len(roots))
	for i, stack := range availableStacks {
		stack.RootBranch = names.Short(stack.RootBranch)
		labels[i] = stack.Label()
		counts[i] = stack.PRCount
	}
	order, err := tui.PromptStackOrder(labels, counts)
	if err != nil {
		return nil, err
	}
	selected := make([]string, len(order))
	for i, index := range order {
		selected[i] = roots[index]
	}
	return selected, nil
}

// PromptStrategy implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptStrategy(plan *mergeAction.Plan, recommended mergeAction.Strategy) (mergeAction.StrategyChoice, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	strategyOptions := []tui.SelectOption{
		{Label: "Bottom-up — Merge each PR in order, starting at the base", Value: mergeStrategyBottomUp},
		{Label: "Ship — Combine all commits into one PR and wait for checks", Value: mergeStrategyShip},
		{Label: "Back to merge targets"},
	}
	if recommended == mergeAction.StrategyShip {
		strategyOptions[0], strategyOptions[1] = strategyOptions[1], strategyOptions[0]
	}
	strategyOptions[0].Label += " (recommended)"

	// Build prompt with branch count for context
	prompt := "Select merge strategy:"
	if plan != nil && len(plan.BranchesToMerge) > 0 {
		prompt = fmt.Sprintf("Select merge strategy for %d branches:", len(plan.BranchesToMerge))
	}

	selectedStrategy, err := tui.PromptSelect(prompt, strategyOptions, 0)
	if err != nil {
		return mergeAction.StrategyChoice{}, fmt.Errorf("strategy selection canceled: %w", err)
	}

	var strategy mergeAction.Strategy
	var wait bool

	switch selectedStrategy {
	case "":
		return mergeAction.StrategyChoice{}, sterrors.ErrBack
	case mergeStrategyBottomUp:
		strategy = mergeAction.StrategyBottomUp
	case mergeStrategyShip:
		strategy = mergeAction.StrategyShip
		// Default to waiting (matches `merge ship --wait=true` CLI default)
		wait = true
	}

	return mergeAction.StrategyChoice{Strategy: strategy, Wait: wait}, nil
}

// PromptConfirm implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptConfirm(message string, defaultYes bool) (bool, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	return tui.PromptWizardConfirm(message, defaultYes)
}

// ShowPlan implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) ShowPlan(plan *mergeAction.Plan, validation *mergeAction.PlanValidation) {
	h.runner.Pause()
	defer h.runner.Resume()

	// Use the plan formatting from the merge package
	planText := mergeAction.FormatMergePlan(plan, validation)
	h.out.Print(planText)
}

// ShowMidStackWarning implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) ShowMidStackWarning(scope string, upstackBranchesInScope []string) {
	h.runner.Pause()
	defer h.runner.Resume()

	h.out.Warn("⚠️  You're mid-stack in scope [%s]", scope)
	h.out.Warn("   Branches above in the same scope won't be merged: %s", strings.Join(upstackBranchesInScope, ", "))
	h.out.Info("   💡 To merge the entire scope, use: stackit merge --scope=%s", scope)
}

// PromptPostMerge implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptPostMerge(hasUncommittedChanges bool, trunkName string) (mergeAction.PostMergeAction, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	h.out.Newline()
	h.out.Success("Merge completed successfully!")

	trunkLabel := fmt.Sprintf("🔄 Switch to trunk and sync (%s)", trunkName)
	if hasUncommittedChanges {
		trunkLabel += " " + style.ColorYellow("(warning: you have local changes)")
	}

	options := []tui.SelectOption{
		{Label: trunkLabel, Value: "trunk-sync"},
		{Label: "Done", Value: mergeStrategyDone},
	}

	selected, err := tui.PromptSelect("What would you like to do in your main workspace?", options, 0)
	if err != nil {
		if errors.Is(err, sterrors.ErrCanceled) {
			return mergeAction.PostMergeDone, nil
		}
		return mergeAction.PostMergeDone, err
	}

	switch selected {
	case "trunk-sync":
		return mergeAction.PostMergeSyncTrunk, nil
	default:
		return mergeAction.PostMergeDone, nil
	}
}

// PromptSimpleMergeConfirm implements InteractiveHandler.
func (h *InteractiveMergeEventHandler) PromptSimpleMergeConfirm(branch mergeAction.BranchMergeInfo, baseBranch string) (bool, error) {
	h.runner.Pause()
	defer h.runner.Resume()

	h.out.Newline()
	h.out.Info("Ready to merge PR #%d: %s", branch.PRNumber, branch.BranchName)
	h.out.Info("Target: %s", baseBranch)
	h.out.Newline()

	return tui.PromptWizardConfirm(fmt.Sprintf("Merge %s into %s?", branch.BranchName, baseBranch), false)
}

// Group represents a group of steps that should be displayed as a single line.
// Exported for use by the TUI component.
type Group struct {
	Label       string
	StepIndices []int
}

// CalculateGroups calculates groups for the TUI
func CalculateGroups(plan *mergeAction.Plan) []Group {
	// Pre-allocate a reasonable capacity for groups
	groups := make([]Group, 0, len(plan.BranchesToMerge)+len(plan.UpstackBranches)+4)
	assigned := make(map[int]bool)

	if plan.Strategy == mergeAction.StrategyShip {
		// For ship strategy: group by step type, not by individual branch
		groups = appendShipGroups(groups, plan, assigned)
	} else {
		// For bottom-up strategy: group by individual PR
		groups = appendBottomUpGroups(groups, plan, assigned)
	}

	// Remaining steps (like PullTrunk) - applies to both strategies
	for i := range len(plan.Steps) {
		if assigned[i] {
			continue
		}

		label := plan.Steps[i].Description
		if plan.Steps[i].StepType == mergeAction.StepPullTrunk {
			label = "Sync trunk"
		}

		groups = append(groups, Group{
			Label:       label,
			StepIndices: []int{i},
		})
		assigned[i] = true
	}

	return groups
}

// appendShipGroups appends groups for ship strategy
func appendShipGroups(groups []Group, plan *mergeAction.Plan, assigned map[int]bool) []Group {
	// 1. Consolidation step
	var consolidationIndices []int
	for i, step := range plan.Steps {
		if step.StepType == mergeAction.StepConsolidate {
			consolidationIndices = append(consolidationIndices, i)
			assigned[i] = true
		}
	}
	if len(consolidationIndices) > 0 {
		groups = append(groups, Group{
			Label:       "Consolidate branches into single PR and wait for merge",
			StepIndices: consolidationIndices,
		})
	}

	// 2. All delete steps grouped together as "Cleanup merged branches"
	var deleteIndices []int
	for i, step := range plan.Steps {
		if step.StepType == mergeAction.StepDeleteBranch && !assigned[i] {
			deleteIndices = append(deleteIndices, i)
			assigned[i] = true
		}
	}
	if len(deleteIndices) > 0 {
		groups = append(groups, Group{
			Label:       "Cleanup merged branches",
			StepIndices: deleteIndices,
		})
	}

	// 3. All restack steps grouped together
	var restackIndices []int
	for i, step := range plan.Steps {
		if step.StepType == mergeAction.StepRestack && !assigned[i] {
			restackIndices = append(restackIndices, i)
			assigned[i] = true
		}
	}
	if len(restackIndices) > 0 {
		groups = append(groups, Group{
			Label:       "Restack upstack branches",
			StepIndices: restackIndices,
		})
	}

	return groups
}

// appendBottomUpGroups appends groups for bottom-up strategy
func appendBottomUpGroups(groups []Group, plan *mergeAction.Plan, assigned map[int]bool) []Group {
	// 1. Create groups for each branch being merged
	for _, branchInfo := range plan.BranchesToMerge {
		var indices []int
		for i, step := range plan.Steps {
			if step.BranchName == branchInfo.BranchName {
				indices = append(indices, i)
				assigned[i] = true
			}
		}
		if len(indices) > 0 {
			groups = append(groups, Group{
				Label:       fmt.Sprintf("PR #%d (%s)", branchInfo.PRNumber, branchInfo.BranchName),
				StepIndices: indices,
			})
		}
	}

	// 2. Create group for upstack branches
	if len(plan.UpstackBranches) > 0 {
		// Build set for O(1) lookup instead of O(n) per step
		upstackSet := xslices.Set(plan.UpstackBranches)

		var indices []int
		for i, step := range plan.Steps {
			if assigned[i] {
				continue
			}
			if upstackSet[step.BranchName] {
				indices = append(indices, i)
				assigned[i] = true
			}
		}
		if len(indices) > 0 {
			groups = append(groups, Group{
				Label:       "Restack upstack branches",
				StepIndices: indices,
			})
		}
	}

	return groups
}
