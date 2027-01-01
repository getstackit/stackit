package actions

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/term"
)

// worktreeEngineFactory builds the engine each parallel restack worker runs in.
type worktreeEngineFactory func(context.Context, engine.WorktreeEngineOptions) (engine.Engine, error)

// RestackDeps are the collaborators the restack command pipeline (PlanRestack,
// RestackAction, RunRestack) needs.
type RestackDeps struct {
	Engine    engine.Engine
	Out       output.Output
	Log       output.Logger
	RepoRoot  string
	Snapshots Snapshots
	moves     git.RestackMoves // sequential groups share one rollback point
	// Interactive and Quiet mirror the global flags; together with the
	// terminal they decide whether RestackAction may prompt to enable rerere.
	Interactive bool
	Quiet       bool
}

// RestackOptions contains options for the restack command
type RestackOptions struct {
	BranchName         string
	Scope              engine.StackRange
	AllStacks          bool
	StackRoots         engine.BranchNames
	ContinueOnConflict bool
	Parallel           bool // Run independent stack groups in parallel worktrees
	Jobs               int  // Number of parallel workers (0 = NumCPU)
	// NonInteractive suppresses every prompt and reports conflicts instead of
	// entering the conflict workflow. Set it for machine-readable output: the
	// workflow prints human guidance and leaves the repository mid-rebase.
	NonInteractive bool
}

// RestackPlan is the precomputed work for a restack operation. Build it via
// PlanRestack, inspect via HasBranches/HasWork, then pass it to RestackAction.
//
// Sharing the plan between the CLI's "is there work?" gate and the action
// itself avoids running engine.PlanRestack twice — that's ~3 git operations
// per branch, ~10ms/branch on a warm filesystem.
type RestackPlan struct {
	opts   RestackOptions
	groups []restackPlannedGroup
	// held lists branches pruned from the plan because a worktree holds them.
	// They never reach the engine, so RestackAction reports them in the
	// summary itself.
	held []RestackHeldInfo
	// newWorktreeEngine overrides how parallel workers build their engines;
	// nil uses engine.NewEngineForWorktree. Tests set it to inject failures.
	newWorktreeEngine worktreeEngineFactory
}

// restackPlannedGroup pairs an independent stack with the engine plan that
// describes which of its branches actually need rebasing. enginePlan is nil
// for empty groups (which never reach the action's main loop).
type restackPlannedGroup struct {
	level          int // selected --from sources run in earlier levels
	rootBranch     string
	sortedBranches engine.Branches
	enginePlan     *engine.RestackPlan
}

// HasBranches reports whether any branch was resolved from the requested
// scope. False means the scope is empty (e.g. on trunk with no children).
func (p *RestackPlan) HasBranches() bool {
	return slices.ContainsFunc(p.groups, func(g restackPlannedGroup) bool {
		return len(g.sortedBranches) > 0
	})
}

// HasHolds reports whether a worktree held back any branch in the requested
// scope. A plan with holds but no branches is incomplete, not empty.
func (p *RestackPlan) HasHolds() bool {
	return len(p.held) > 0
}

// HasWork reports whether any resolved branch needs an actual rebase.
// Branches that are up-to-date, locked, or frozen do not count.
func (p *RestackPlan) HasWork() bool {
	for _, g := range p.groups {
		if g.enginePlan == nil {
			continue
		}
		if g.enginePlan.HasWork() {
			return true
		}
	}
	return false
}

// BranchCount returns the total number of branches across all groups.
func (p *RestackPlan) BranchCount() int {
	n := 0
	for _, g := range p.groups {
		n += len(g.sortedBranches)
	}
	return n
}

// RestackPlanningError identifies the scope left untouched when an engine
// inspection fails before the command starts sending progress.
type RestackPlanningError struct {
	Cause   error
	Blocked []string
	Held    []RestackHeldInfo
}

func (e *RestackPlanningError) Error() string { return e.Cause.Error() }
func (e *RestackPlanningError) Unwrap() error { return e.Cause }

// PlanRestack resolves the branch groups for opts and pre-computes the
// engine restack plan for each group. Pass the result to RestackAction to
// skip recomputing those plans during execution.
//
// The per-group engine plan is *not* reused in parallel mode — each worktree
// has its own engine and must compute its own plan against worktree-local
// state.
func PlanRestack(ctx context.Context, deps RestackDeps, opts RestackOptions) (*RestackPlan, error) {
	eng := deps.Engine
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	rawGroups, err := planRestackBranchGroups(eng, graph, opts)
	if err != nil {
		return nil, err
	}
	// Drop dirty-worktree stacks before the guard so a restack that has nothing
	// left to move is a no-op rather than a guard error.
	rawGroups, held := skipDirtyWorktreeStacks(ctx, deps, graph.Snapshot(), rawGroups)
	if err := guardUnpushedTrunk(ctx, eng, rawGroups); err != nil {
		return nil, err
	}
	plan := &RestackPlan{opts: opts, held: held}
	for _, g := range rawGroups {
		sorted := graph.Snapshot().SortBranchesTopologically(g.branches)
		var enginePlan *engine.RestackPlan
		if len(sorted) > 0 {
			enginePlan, err = eng.PlanRestack(ctx, sorted)
			if err != nil {
				failure := &RestackPlanningError{Cause: err, Held: held}
				for _, group := range rawGroups {
					failure.Blocked = append(failure.Blocked, group.branches.Names()...)
				}
				return nil, failure
			}
		}
		plan.groups = append(plan.groups, restackPlannedGroup{
			rootBranch:     g.rootBranch,
			sortedBranches: sorted,
			enginePlan:     enginePlan,
		})
	}
	if err := orderRestackGroups(graph.Snapshot(), plan.groups); err != nil {
		return nil, err
	}
	return plan, nil
}

// Ownership stacks are independent for edits but --from adds a dependency
// for replay. Order only selected groups, leaving unrelated work parallel.
func orderRestackGroups(snapshot *engine.StackSnapshot, groups []restackPlannedGroup) error {
	byRoot := make(map[string]*restackPlannedGroup, len(groups))
	for i := range groups {
		byRoot[groups[i].rootBranch] = &groups[i]
	}
	done := make(map[string]bool)
	var visit func(*restackPlannedGroup) error
	visit = func(g *restackPlannedGroup) error {
		if done[g.rootBranch] {
			return nil
		}
		if g.level < 0 {
			return fmt.Errorf("worktree dependency cycle through %s", g.rootBranch)
		}
		g.level = -1
		level := 0
		if base := snapshot.WorktreeDependency(g.rootBranch); base != "" {
			if source := byRoot[snapshot.StackRoot(base)]; source != nil {
				if err := visit(source); err != nil {
					return err
				}
				level = source.level + 1
			}
		}
		g.level = level
		done[g.rootBranch] = true
		return nil
	}
	for i := range groups {
		if err := visit(&groups[i]); err != nil {
			return err
		}
	}
	slices.SortStableFunc(groups, func(a, b restackPlannedGroup) int { return cmp.Compare(a.level, b.level) })
	return nil
}

// RestackAction performs the restack operation using a pre-computed plan.
// Build the plan via PlanRestack — callers are expected to use the plan to
// gate UX decisions (e.g. whether to start a TUI), so requiring it here
// keeps the two phases consistent.
func RestackAction(ctx context.Context, deps RestackDeps, plan *RestackPlan, handler RestackHandler) error {
	if plan == nil {
		return errors.New("restack plan is required")
	}
	out := deps.Out
	opts := plan.opts

	if handler == nil {
		handler = &NullRestackHandler{}
	}

	branchCount := plan.BranchCount()
	if branchCount == 0 {
		if !plan.HasHolds() {
			out.Info("No branches to restack.")
			return nil
		}
		// Every branch in scope was held back: report that as an incomplete
		// restack rather than "nothing to do".
		handler.OnRestackStart(0)
		handler.OnRestackComplete(RestackSummary{Held: plan.held})
		return nil
	}

	deps.Log.Info("restack started branchCount=%v", branchCount)

	// Restack is repository reconciliation, like sync: it may run from any
	// worktree, but the engine holds branches whose checked-out worktree is
	// dirty or cannot be inspected. Content-editing actions keep the ownership
	// guard; applying it here would make unrelated main-repo stacks an
	// all-or-nothing casualty of one managed worktree.
	parallelDispatch := opts.Parallel && len(plan.groups) > 1

	// Take snapshot before modifying the repository. Skip it when no branch
	// actually needs a rebase: an up-to-date restack mutates nothing, so there
	// is nothing to undo and the snapshot is pure overhead (it hits every no-op
	// restack, and sync runs restack often).
	//
	// The sequential path can skip safely because HasWork() is the same
	// predicate restackBranchesWithPlan early-returns on, so a false verdict
	// provably means no mutation. Parallel dispatch has no such guarantee, and
	// an undo snapshot is exactly what you want when that reasoning is wrong.
	if plan.HasWork() || parallelDispatch {
		snapshotOpts := NewSnapshot("restack",
			WithArg(opts.BranchName),
			WithFlag(opts.AllStacks, "--all-stacks"),
			WithFlagValue("--stacks", strings.Join(opts.StackRoots, ",")),
			WithFlag(opts.ContinueOnConflict, "--continue-on-conflict"),
			WithFlag(opts.Parallel, "--parallel"),
		)
		deps.Snapshots.Take(ctx, snapshotOpts)
	}

	// A routine conflict under NonInteractive is data, not an error: report it
	// like --continue-on-conflict rather than entering the workflow.
	policy := RestackConflictEnterWorkflow
	prompter, _ := handler.(RestackConflictPrompter)
	switch {
	case opts.ContinueOnConflict || opts.NonInteractive:
		policy = RestackConflictReport
	case prompter != nil && prompter.IsInteractive():
		policy = RestackConflictPrompt
	}

	_, err := RunRestack(ctx, deps, RestackRequest{
		groups:            plan.groups,
		held:              plan.held,
		newWorktreeEngine: plan.newWorktreeEngine,
		ConflictPolicy:    policy,
		Prompter:          prompter,
		PromptRerere:      deps.Interactive && !deps.Quiet && term.IsInteractive() && !opts.NonInteractive,
		Parallel:          parallelDispatch,
		Jobs:              opts.Jobs,
	}, handler)
	if err != nil {
		return fmt.Errorf("restack failed: %w", err)
	}
	return nil
}

// guardUnpushedTrunk refuses to restack when the local trunk has commits that
// are not on its remote-tracking branch (origin/<trunk>). Restacking rebases
// trunk-anchored branches onto the LOCAL trunk tip, so un-pushed/divergent
// trunk commits would be baked into the stack — work that only exists locally
// and may never land as-is. Reconciling trunk with the remote first (sync, or a
// push) keeps restack building only on commits that exist on origin/<trunk>.
//
// It is a no-op when there is no work to do, and for repos with no
// remote-tracking trunk ref (local-only, never fetched, fresh clone), which the
// engine reports via HasRemoteRef=false.
func guardUnpushedTrunk(ctx context.Context, eng engine.BranchReader, groups []restackBranchGroup) error {
	hasBranches := slices.ContainsFunc(groups, func(g restackBranchGroup) bool { return len(g.branches) > 0 })
	if !hasBranches {
		return nil
	}

	state := eng.TrunkRemoteState(ctx)
	if !state.AheadOrDiverged {
		return nil
	}
	return fmt.Errorf(
		"local trunk %q has commits that are not on %q; restack would build the stack on those un-pushed commits.\n"+
			"Reconcile trunk with the remote first (run `stackit sync`, or push trunk) so restack only builds on %s",
		eng.Trunk().Name(), state.RemoteRef, state.RemoteRef,
	)
}

type restackBranchGroup struct {
	rootBranch string // independent stack root name (direct child of trunk)
	branches   engine.Branches
}

// planRestackBranchGroups computes the branch groups that RestackAction would
// process for the given options. Extracted so callers can detect "no work"
// before starting an interactive TUI (which would otherwise leak terminal
// codes when the action returns immediately).
func planRestackBranchGroups(eng engine.BranchLookup, graph *engine.StackGraph, opts RestackOptions) ([]restackBranchGroup, error) {
	if opts.AllStacks || len(opts.StackRoots) > 0 {
		return branchGroupsForIndependentStacks(eng, graph.Snapshot(), opts)
	}
	// A typo'd --branch would otherwise produce an empty range and a silent
	// "No branches to restack." success.
	if _, exists := graph.Snapshot().Branch(opts.BranchName); !exists {
		return nil, fmt.Errorf("branch %s does not exist", opts.BranchName)
	}
	branch := eng.GetBranch(opts.BranchName)
	branches := graph.Range(branch, opts.Scope).WithoutTrunk()
	return []restackBranchGroup{{
		branches: branches,
	}}, nil
}

// skipDirtyWorktreeStacks drops branches that cannot be restacked without
// leaving a worktree out of sync with its own branch ref, warning once for each.
//
// Moving a branch's ref is only half the operation: the worktree holding that
// branch has to be reset to match. That reset is suppressed while the worktree
// has uncommitted tracked changes, because it would discard them — which leaves
// the worktree on the old commit's content under a moved ref. `git status` then
// reports the new commit's files as deleted, and the next `stackit modify -a`
// commits that deletion into the stack. Not restacking at all is the safe
// outcome, and it self-heals once the user commits or stashes.
//
// Two cases, because the unit that must be held back differs:
//
//   - A dirty *managed* worktree holds a whole stack, and its anchor is that
//     stack's root, so the entire stack is dropped. This also matches what sync
//     has always done (internal/actions/sync/sync.go).
//   - Any other worktree — including the main one, which `stackit restack` is
//     normally run from — holds a single branch, so only that branch is dropped.
//     Its descendants stay: they are still correctly based on a branch that did
//     not move, so restacking them is a no-op rather than a hazard.
func skipDirtyWorktreeStacks(ctx context.Context, deps RestackDeps, topology *engine.StackSnapshot, groups []restackBranchGroup) ([]restackBranchGroup, []RestackHeldInfo) {
	report := CollectRestackWorktreeHolds(ctx, deps.Engine, topology)
	for _, message := range report.Messages() {
		deps.Out.Warn("%s", message)
	}

	var held []RestackHeldInfo
	kept := make([]restackBranchGroup, 0, len(groups))
	for _, g := range groups {
		built, groupHeld := report.Filter(topology, g.branches)
		held = append(held, groupHeld...)
		if len(built) > 0 {
			kept = append(kept, restackBranchGroup{rootBranch: g.rootBranch, branches: built})
		}
	}
	return kept, held
}

func branchGroupsForIndependentStacks(eng engine.BranchLookup, snapshot *engine.StackSnapshot, opts RestackOptions) ([]restackBranchGroup, error) {
	stacks, err := snapshot.SelectStacks(opts.StackRoots)
	if err != nil {
		return nil, err
	}

	groups := make([]restackBranchGroup, 0, len(stacks))
	for _, stack := range stacks {
		names := stack.Branches()
		branches := engine.NewBranchesBuilder(len(names))
		for _, name := range names {
			b, _ := snapshot.Branch(name)
			if b.Parent != "" && name != snapshot.TrunkName() {
				branches.Add(eng.GetBranch(name))
			}
		}
		if built := branches.Build(); len(built) > 0 {
			groups = append(groups, restackBranchGroup{
				rootBranch: stack.Root().Name,
				branches:   built,
			})
		}
	}
	return groups, nil
}
