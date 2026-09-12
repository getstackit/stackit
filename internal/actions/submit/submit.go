// Package submit provides functionality for submitting stacked branches as pull requests.
package submit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/getstackit/stackit/internal/browser"
	"github.com/getstackit/stackit/internal/workpool"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/pr"
)

// msgSubmitFailed is the completion message for a failed submit.
const msgSubmitFailed = "Submit failed"

// Options contains options for the submit command
// PRTextSource says where submit takes PR titles and descriptions from.
type PRTextSource int

const (
	// PRTextExisting keeps each PR's existing text, generating only what is missing.
	PRTextExisting PRTextSource = iota
	// PRTextRegenerate rebuilds text from current commits, replacing what exists.
	PRTextRegenerate
)

type Options struct {
	Branch               string
	StackRange           engine.StackRange
	Force                bool
	DryRun               bool
	Confirm              bool
	UpdateOnly           bool
	Always               bool
	Text                 PRTextSource
	Restack              bool
	Draft                bool
	Publish              bool
	Edit                 bool
	EditTitle            bool
	EditDescription      bool
	NoEdit               bool
	NoEditTitle          bool
	NoEditDescription    bool
	Reviewers            string
	TeamReviewers        string
	MergeWhenReady       bool
	RerequestReview      bool
	View                 bool
	Web                  bool
	Comment              string
	TargetTrunk          string
	IgnoreOutOfSyncTrunk bool
	SubmitFooter         bool // Whether to include PR footer (from config)
	NoLabels             bool // Skip applying default labels from config
	NoAssignees          bool // Skip applying default assignees from config
	CreateGitHubStack    bool // Create native GitHub Stack metadata after submitting PRs

	// Config-driven options (these are merged with flags)
	ConfigDraft       bool     // Default draft mode from config
	ConfigGitHubStack bool     // Sync native GitHub Stack metadata for eligible submits
	ConfigWeb         string   // When to open browser from config (always/created/never)
	ConfigLabels      []string // Default labels from config
	ConfigReviewers   []string // Default reviewers from config
	ConfigAssignees   []string // Default assignees from config
}

// Info contains information about a branch to submit
type Info struct {
	BranchName string
	Head       string
	Base       string
	HeadSHA    string
	BaseSHA    string
	Action     engine.SubmitAction
	PRNumber   *git.PRNumber
	Metadata   *PRMetadata
}

type nativeStackSyncMode uint8

const (
	nativeStackSyncDisabled nativeStackSyncMode = iota
	nativeStackSyncConfigured
	nativeStackSyncExplicit
)

func (m nativeStackSyncMode) IsExplicit() bool {
	return m == nativeStackSyncExplicit
}

// nativeStackChain is one root-to-tip branch chain that GitHub can represent
// as a native Stack. A submit selection may contain several such chains.
type nativeStackChain struct {
	Root     engine.Branch
	Branches engine.Branches
}

type nativeStackChainSkip struct {
	Chain  nativeStackChain
	Reason error
}

func (s nativeStackChainSkip) Error() string {
	return fmt.Sprintf("native GitHub Stack rooted at %q: %v", s.Chain.Root.Name(), s.Reason)
}

// nativeStackSyncPlan keeps valid chains separate from components that cannot
// be represented by GitHub. This lets configured sync proceed for every
// eligible chain while still reporting invalid components individually.
type nativeStackSyncPlan struct {
	Eligible []nativeStackChain
	Skipped  []nativeStackChainSkip
}

func (p nativeStackSyncPlan) HasEligibleChains() bool {
	return len(p.Eligible) > 0
}

// Action performs the submit operation with an event handler for progress feedback.
func Action(ctx context.Context, deps Deps, opts Options, handler Handler) error {
	start := time.Now()
	// Validate flags
	if opts.Draft && opts.Publish {
		return errors.New("can't use both --publish and --draft flags in one command")
	}
	eng := deps.Engine

	// Determine target branch (explicit --branch flag or current branch)
	var targetBranch engine.Branch
	if opts.Branch != "" {
		targetBranch = eng.GetBranch(opts.Branch)
	} else if cb := eng.CurrentBranch(ctx); cb != nil {
		targetBranch = *cb
	}

	// Check if target branch is untracked
	if targetBranch.Name() != "" && !targetBranch.IsTracked() && !targetBranch.IsTrunk() {
		branchName := targetBranch.Name()
		if !handler.IsInteractive() {
			// Non-interactive: inform and exit gracefully
			deps.Out.Info("Branch %s is not tracked by stackit.", branchName)
			deps.Out.Tip("Run 'stackit track' to track this branch, then try again.")
			handler.OnEvent(CompletionEvent{Outcome: OutcomeNothingToSubmit, Message: "Branch not tracked"})
			return nil
		}

		// Interactive: prompt to track
		message := fmt.Sprintf("Branch %s is not tracked. Track it with %s as parent?",
			branchName, eng.Trunk().Name())
		shouldTrack, err := handler.Confirm(message, true)
		if err != nil {
			return err
		}
		if !shouldTrack {
			deps.Out.Info("Skipping. Use 'stackit track --parent <branch>' for a different parent.")
			handler.OnEvent(CompletionEvent{Outcome: OutcomeNothingToSubmit, Message: "Tracking declined"})
			return nil
		}

		// Track the branch
		if err := eng.TrackBranch(ctx, branchName, eng.Trunk().Name()); err != nil {
			return fmt.Errorf("failed to track branch: %w", err)
		}
		deps.Out.Info("Tracked %s with parent %s.", branchName, eng.Trunk().Name())
	}

	// Get branches to submit
	branches, err := getBranchesToSubmit(ctx, eng, opts)
	if err != nil {
		return err
	}
	if len(branches) == 0 {
		// Standing on trunk is the most common reason there is nothing in scope:
		// submit defaults to downstack, and downstack from trunk is just trunk
		// (filtered out above). Surface a distinct outcome so the adapter can
		// point the user at creating or checking out a branch rather than
		// printing a bare "nothing to submit".
		if opts.Branch == "" {
			if cb := eng.CurrentBranch(ctx); cb != nil && cb.IsTrunk() {
				handler.OnEvent(CompletionEvent{
					Outcome: OutcomeOnTrunk,
					Message: fmt.Sprintf("You're on %s — nothing to submit from here.", cb.Name()),
				})
				return nil
			}
		}
		handler.OnEvent(CompletionEvent{Outcome: OutcomeNothingToSubmit, Message: "No branches to submit"})
		return nil
	}

	deps.Log.Info("submit started branchCount=%v dryRun=%v", len(branches), opts.DryRun)

	// Get current branch for display purposes (used to highlight in tree view)
	currentBranch := eng.CurrentBranch(ctx)
	currentBranchName := ""
	if currentBranch != nil {
		currentBranchName = currentBranch.Name()
	}

	// Build tree structure for display
	branchObjs := make(engine.Branches, len(branches))
	for i, branchName := range branches {
		branchObjs[i] = eng.GetBranch(branchName)
	}
	// Configured Stack sync is assessed against the final submitted branch list
	// after validation. The explicit flag remains strict.
	nativeStackMode := nativeStackSyncModeFor(deps.Config, opts)
	// Resolve up-to-date status for every branch in one batched parent-revision
	// read rather than a per-branch IsBranchUpToDate() (each of which shells a
	// separate `git rev-parse` for the parent).
	statuses := eng.ReadBranchStatuses(ctx, branchObjs)

	fixedMap := make(map[string]bool)
	scopeMap := make(map[string]string)
	worktreeMap := make(map[string]engine.WorktreePath)

	// Look up managed worktrees once and index by stack root, rather than
	// calling GetWorktreeForStack per branch (each call reads a git ref plus
	// a blob). Branches sharing a stack root would otherwise repeat the same
	// lookup.
	worktreeByStackRoot := make(map[string]engine.WorktreePath)
	if worktrees, err := eng.ListManagedWorktrees(ctx); err == nil {
		for _, wt := range worktrees {
			worktreeByStackRoot[wt.AnchorBranch] = wt.Path
		}
	}

	for i, branchName := range branches {
		branch := branchObjs[i]
		fixedMap[branchName] = statuses.IsUpToDate(branch)
		scopeMap[branchName] = branch.Scope().String()

		// Check if this branch belongs to a stack with a managed worktree.
		stackRoot := eng.GetStackRootForBranch(branch)
		if path, ok := worktreeByStackRoot[stackRoot]; ok {
			worktreeMap[branchName] = path
		}
	}

	stackSnapshot := buildStackSnapshot(eng, branchObjs, currentBranchName, eng.Trunk().Name(), fixedMap, scopeMap, worktreeMap)

	// Display the stack
	handler.OnEvent(StackDisplayEvent{
		Stack: stackSnapshot,
	})

	// Restack if requested
	if opts.Restack {
		// Only when a branch actually needs it: submit runs constantly, and a
		// stack that is already stacked correctly must not pay for a snapshot.
		// When the restack does run it can halt on a conflict, and abort needs
		// a rollback point belonging to this submit rather than to whatever
		// command snapshotted last. Reuses the batched statuses read above;
		// per-branch NeedsRestack() would shell a git rev-parse each.
		if slices.ContainsFunc(branchObjs, func(b engine.Branch) bool { return !statuses.IsUpToDate(b) }) {
			deps.Snapshots.Take(ctx, actions.NewSnapshot("submit",
				actions.WithFlag(opts.Restack, "--restack"),
			))
		}
		handler.OnEvent(RestackEvent{Started: true})
		restack, err := actions.RunRestack(ctx, deps.Restack, actions.RestackRequest{
			Branches:       branchObjs,
			ConflictPolicy: actions.RestackConflictEnterWorkflow,
		}, actions.RestackBranchFunc(func(event actions.RestackBranchEvent) {
			handler.OnEvent(RestackBranchEvent{RestackBranchEvent: event})
		}))
		if err != nil {
			return fmt.Errorf("failed to restack branches: %w", err)
		}
		handler.OnEvent(RestackEvent{Completed: true, Summary: restack.Summary})
	}

	// Validate and prepare branches
	handler.OnEvent(PreparingEvent{})

	// Read remote branch status (one `git ls-remote`) concurrently with
	// validation's PR-info sync (one GraphQL query) for real submits. Dry runs use
	// the engine's lazy batched status path below so create-only stacks stay
	// offline. The snapshot reflects post-restack local SHAs and is reused by
	// planning and the push below, so a real submit reads the remote ref list
	// exactly once. The channel is buffered so the goroutine never blocks even if
	// validation returns early.
	var remoteStatusCh chan engine.BranchRemoteStatuses
	if !opts.DryRun {
		remoteStatusCh = make(chan engine.BranchRemoteStatuses, 1)
		remoteCtx, cancelRemote := git.WithRemoteOperationTimeout(ctx)
		go func() {
			defer cancelRemote()
			remoteStatusCh <- eng.ReadBranchRemoteStatuses(remoteCtx, branchObjs)
		}()
	}

	submittable, err := ValidateBranchesToSubmit(ctx, deps, branches)
	if err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}
	if len(submittable) != len(branches) {
		// Validation pruned unsubmittable subtrees (warned above); narrow the
		// submission to the survivors.
		branches = submittable
		branchObjs = make(engine.Branches, len(branches))
		for i, branchName := range branches {
			branchObjs[i] = eng.GetBranch(branchName)
		}
	}
	// Resolve native Stack chains from the final branch list. Submit validation
	// can prune stale descendants, so resolving earlier could let a one-PR list
	// perform normal PR writes before an explicitly requested native Stack
	// creation fails.
	var nativeStackPlan nativeStackSyncPlan
	if nativeStackMode != nativeStackSyncDisabled {
		var err error
		nativeStackPlan, err = planNativeStackSync(ctx, deps.Config, eng, branchObjs)
		if err != nil {
			if nativeStackMode.IsExplicit() {
				return err
			}
			// Configured sync is best-effort. Failing here would break every
			// multi-branch submit for a team whose .stackit.yaml enables the
			// key without stack.shape=linear, including submits nested inside
			// merge and lock.
			handler.OnEvent(GitHubStackSkippedEvent{Reason: err.Error()})
		} else {
			if nativeStackMode.IsExplicit() && len(nativeStackPlan.Skipped) > 0 {
				return nativeStackPlan.Skipped[0].Reason
			}
			if !nativeStackMode.IsExplicit() {
				for _, skipped := range nativeStackPlan.Skipped {
					handler.OnEvent(GitHubStackSkippedEvent{Reason: skipped.Error()})
				}
			}
			if nativeStackMode.IsExplicit() && !nativeStackPlan.HasEligibleChains() {
				return errors.New("a GitHub Stack requires at least two pull requests")
			}
		}
	}

	var remoteStatuses engine.BranchRemoteStatuses
	if remoteStatusCh != nil {
		remoteStatuses = <-remoteStatusCh
	}

	// Branches with no commits still submit (an empty PR can be a placeholder),
	// but the plan flags them and interactive runs confirm first.
	emptyMap := eng.BatchIsBranchEmpty(ctx, branches)

	// Prepare branches for submit (show planning phase with current indicator)
	submissionInfos, err := prepareBranchesForSubmit(ctx, deps, branchObjs, opts, currentBranchName, remoteStatuses, emptyMap, handler)
	if err != nil {
		return fmt.Errorf("failed to prepare branches: %w", err)
	}
	handler.OnEvent(PlanningCompleteEvent{})

	// Check if we should abort
	if opts.DryRun {
		handler.OnEvent(CompletionEvent{Outcome: OutcomeDryRun, Message: "Dry run complete"})
		return nil
	}

	if len(submissionInfos) == 0 {
		if nativeStackPlan.HasEligibleChains() {
			if err := publishGitHubStackMetadata(ctx, deps, nativeStackPlan.Eligible, handler); err != nil {
				if nativeStackMode.IsExplicit() {
					handler.OnEvent(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
					return fmt.Errorf("PRs are already up to date, but creating native GitHub Stack metadata failed: %w", err)
				}
				handler.OnEvent(GitHubStackSkippedEvent{Reason: err.Error()})
				handler.OnEvent(CompletionEvent{Outcome: OutcomeUpToDate, Message: "All PRs up to date"})
				return nil
			}
			handler.OnEvent(CompletionEvent{Outcome: OutcomeComplete, Message: "GitHub Stack metadata submitted", Duration: time.Since(start)})
			return nil
		}
		handler.OnEvent(CompletionEvent{Outcome: OutcomeUpToDate, Message: "All PRs up to date"})
		return nil
	}

	// Confirm empty branches interactively. --confirm already prompts below
	// with the full plan visible, so don't ask twice.
	emptyCount := 0
	for _, info := range submissionInfos {
		if emptyMap[info.BranchName] {
			emptyCount++
		}
	}
	if emptyCount > 0 && handler.IsInteractive() && !opts.Confirm {
		message := fmt.Sprintf("%d branches have no commits — submit anyway?", emptyCount)
		if emptyCount == 1 {
			message = "1 branch has no commits — submit anyway?"
		}
		confirmed, err := handler.Confirm(message, true)
		if err != nil {
			return fmt.Errorf("confirmation canceled: %w", err)
		}
		if !confirmed {
			handler.OnEvent(CompletionEvent{Outcome: OutcomeCanceled, Message: "Submit canceled"})
			return nil
		}
	}

	// Handle interactive confirmation
	if opts.Confirm {
		confirmed, err := handler.Confirm(confirmPrompt(submissionInfos), true)
		if err != nil {
			return fmt.Errorf("confirmation canceled: %w", err)
		}
		if !confirmed {
			handler.OnEvent(CompletionEvent{Outcome: OutcomeCanceled, Message: "Submit canceled"})
			return nil
		}
	}

	if opts.regenerate() {
		composeRegeneratedBodies(ctx, deps, opts, submissionInfos)
	}

	// Build branch info for submission start event. Track whether every action
	// is a create — new stacks submit sequentially so PRs get sequential numbers.
	branchInfos := make([]BranchInfo, len(submissionInfos))
	allCreates := true
	for i, info := range submissionInfos {
		branchInfos[i] = BranchInfo{
			Name:     info.BranchName,
			Action:   info.Action,
			PRNumber: info.PRNumber,
		}
		if info.Action != engine.SubmitActionCreate {
			allCreates = false
		}
	}

	// Start submission phase with a worker pool to avoid spawning too many goroutines
	handler.OnEvent(SubmissionStartEvent{Branches: branchInfos})

	if _, err := deps.requireGitHub(); err != nil {
		return err
	}
	remote := eng.GetRemote(ctx)

	// Record every branch this submit is about to write before touching the
	// remote. Pushing succeeds independently of the PR write that follows, and
	// a successful push makes the branch look in sync — so without this marker
	// a submit that dies between the two reports "nothing to submit" on the
	// next run and the PR keeps the stale title, body, and base. The marker is
	// cleared per branch as its PR write lands.
	submitted := newSubmittedBranches(len(submissionInfos))
	if err := eng.MarkBranchesSubmitPending(ctx, infoNames(submissionInfos)); err != nil {
		// Non-fatal: losing the marker only costs the retry on a later
		// failure, and refusing to submit over it would be worse.
		deps.Out.Debug("Failed to record pending submit: %v", err)
	}

	// Push every branch that needs it in a single git invocation instead of one
	// `git push` per branch (N network round trips). The force-with-lease guards
	// reuse remoteStatuses prefetched above, so no further `git ls-remote` runs.
	// The push runs before the create/update loop so every ref exists on the
	// remote before its PR is created; the per-branch result is consumed by
	// submitBranch below.
	pushResults := pushSubmittedBranches(ctx, deps, opts, submissionInfos, remote, remoteStatuses, handler)

	// New stacks submit one at a time so PR numbers come out in stack order;
	// updates to existing PRs run in parallel.
	workers := 0
	if allCreates {
		workers = 1
	}
	submitErr := workpool.RunAll(submissionInfos, workers, func(info Info) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := submitBranch(ctx, deps, info, opts, handler, pushResults); err != nil {
			return err
		}
		submitted.add(info.BranchName)
		return nil
	})

	// Clear the marker only for branches whose PR write landed. Anything left
	// marked is retried by the next submit.
	if err := eng.ClearBranchesSubmitPending(ctx, submitted.names()); err != nil {
		deps.Out.Debug("Failed to clear pending submit: %v", err)
	}

	if submitErr != nil {
		handler.OnEvent(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
		return submitErr
	}

	// Update PR body footers with per-branch progress. Fetch every PR's current
	// content in one GraphQL query up front (instead of a GET per branch), then
	// apply each footer/title update in parallel.
	if opts.SubmitFooter {
		prContent := deps.PRSync.FetchContent(ctx, branches)
		if opts.regenerate() {
			overlaySentContent(prContent, submissionInfos)
		}
		workpool.Run(branches, func(name string) {
			handler.OnEvent(BranchProgressEvent{
				BranchName: name,
				Status:     StatusSyncing,
			})
			deps.PRSync.UpdateBranch(ctx, name, prContent)
			handler.OnEvent(BranchProgressEvent{
				BranchName: name,
				Status:     StatusDone,
			})
		})
	}

	// Push metadata refs for successfully submitted branches
	if err := pushMetadataRefs(ctx, deps, branchObjs); err != nil {
		handler.OnEvent(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
		return fmt.Errorf("failed to push metadata to remote: %w. Your PRs were created/updated successfully, but metadata sync failed. Run 'st sync' and try submitting again", err)
	}

	if nativeStackPlan.HasEligibleChains() {
		if err := publishGitHubStackMetadata(ctx, deps, nativeStackPlan.Eligible, handler); err != nil {
			if nativeStackMode.IsExplicit() {
				handler.OnEvent(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
				return fmt.Errorf("PRs were submitted successfully, but creating native GitHub Stack metadata failed: %w", err)
			}
			// Every PR already landed. Reporting the run as failed would exit
			// non-zero on work that fully succeeded, so surface the Stacks API
			// problem as a warning instead.
			handler.OnEvent(GitHubStackSkippedEvent{Reason: err.Error()})
		}
	}

	deps.Log.Info("submit completed branchCount=%v", len(branches))

	handler.OnEvent(CompletionEvent{Outcome: OutcomeComplete, Message: "Submit complete", Duration: time.Since(start)})
	return nil
}

func nativeStackSyncModeFor(cfg Config, opts Options) nativeStackSyncMode {
	if opts.CreateGitHubStack {
		return nativeStackSyncExplicit
	}
	if opts.ConfigGitHubStack || cfg != nil && cfg.GitHubStack() {
		return nativeStackSyncConfigured
	}
	return nativeStackSyncDisabled
}

func publishGitHubStackMetadata(ctx context.Context, deps Deps, chains []nativeStackChain, handler Handler) error {
	var errs []error
	for _, chain := range chains {
		stack, pullRequests, action, err := createGitHubStackMetadata(ctx, deps, chain.Branches)
		if err != nil {
			errs = append(errs, fmt.Errorf("native GitHub Stack rooted at %q: %w", chain.Root.Name(), err))
			continue
		}
		handler.OnEvent(GitHubStackSyncedEvent{Number: stack.Number, PullRequests: pullRequests, Action: action})
	}
	return errors.Join(errs...)
}

// planNativeStackSync partitions the submitted forest and classifies every
// component. Singleton chains are intentionally ignored: GitHub requires at
// least two pull requests for a native Stack.
func planNativeStackSync(ctx context.Context, cfg Config, eng engine.StackNavigator, branches engine.Branches) (nativeStackSyncPlan, error) {
	if cfg == nil || !cfg.LinearStacks() {
		return nativeStackSyncPlan{}, errors.New("native GitHub Stack creation requires stack.shape=linear; run 'stackit config set stack.shape linear'")
	}

	chains := partitionGitHubStackChains(ctx, eng, branches)
	plan := nativeStackSyncPlan{Eligible: make([]nativeStackChain, 0, len(chains))}
	for _, chain := range chains {
		component := nativeStackChain{Root: chain[0], Branches: chain}
		switch {
		case len(chain) < github.MinStackPullRequests:
			continue
		case len(chain) > github.MaxStackPullRequests:
			plan.Skipped = append(plan.Skipped, nativeStackChainSkip{
				Chain:  component,
				Reason: fmt.Errorf("a GitHub Stack supports at most %d pull requests (got %d)", github.MaxStackPullRequests, len(chain)),
			})
			continue
		}
		if err := validateGitHubStackChain(ctx, eng, chain); err != nil {
			plan.Skipped = append(plan.Skipped, nativeStackChainSkip{Chain: component, Reason: err})
			continue
		}
		plan.Eligible = append(plan.Eligible, component)
	}
	return plan, nil
}

// partitionGitHubStackChains separates a submission's branches by the first
// selected ancestor. `submit --stack` from trunk intentionally includes every
// independent Stackit stack; GitHub needs those roots synchronized as distinct
// native Stacks rather than one invalid combined chain.
func partitionGitHubStackChains(ctx context.Context, eng engine.StackNavigator, branches engine.Branches) []engine.Branches {
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	selected := make(map[string]bool, len(branches))
	for _, branch := range branches {
		selected[branch.Name()] = true
	}

	chainsByRoot := make(map[string]int)
	chains := make([]engine.Branches, 0)
	for _, branch := range branches {
		root := branch
		for parentName := graph.Parent(root); selected[parentName]; parentName = graph.Parent(root) {
			root = eng.GetBranch(parentName)
		}

		index, ok := chainsByRoot[root.Name()]
		if !ok {
			index = len(chains)
			chainsByRoot[root.Name()] = index
			chains = append(chains, nil)
		}
		chains[index] = append(chains[index], branch)
	}
	return chains
}

// validateGitHubStackChain requires the submitted branches to form one
// contiguous chain, each stacked directly on the one before it. Branches arrive
// bottom-to-top from StackGraph.Range.
//
// A selected component with a fork cannot be represented as a native GitHub
// Stack. Independent roots are partitioned before this validation runs.
func validateGitHubStackChain(ctx context.Context, eng engine.StackNavigator, branches engine.Branches) error {
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	trunk := eng.Trunk().Name()
	for i := 1; i < len(branches); i++ {
		parent := graph.Parent(branches[i])
		previous := branches[i-1].Name()
		if parent == previous {
			continue
		}
		if parent == trunk {
			return fmt.Errorf("branches %q and %q are in different stacks; native GitHub Stacks require a single linear chain", previous, branches[i].Name())
		}
		return fmt.Errorf("branch %q is stacked on %q, not on %q; native GitHub Stacks require a single linear chain", branches[i].Name(), parent, previous)
	}
	return nil
}

// createGitHubStackMetadata reconciles GitHub's native Stack resource after the
// normal submit flow has created or updated every PR in the selected chain.
func createGitHubStackMetadata(ctx context.Context, deps Deps, branches engine.Branches) (*github.StackInfo, []git.PRNumber, github.StackSyncAction, error) {
	if err := github.ValidateStackPullRequestCount(len(branches)); err != nil {
		return nil, nil, "", err
	}

	pullRequests := make([]git.PRNumber, 0, len(branches))
	for _, branch := range branches {
		pr, err := branch.PrInfo()
		if err != nil || pr == nil || pr.Number() == nil {
			return nil, nil, "", fmt.Errorf("branch %q has no submitted pull request", branch.Name())
		}
		pullRequests = append(pullRequests, *pr.Number())
	}

	client, err := deps.requireGitHub()
	if err != nil {
		return nil, nil, "", err
	}
	stackClient, ok := client.(github.StackClient)
	if !ok {
		return nil, nil, "", errors.New("GitHub Stack API is unavailable for this client")
	}

	remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
	defer cancel()
	stack, action, err := github.EnsureStack(remoteCtx, stackClient, pullRequests)
	if err != nil {
		return nil, nil, "", err
	}
	return stack, pullRequests, action, nil
}

// dissolveGitHubStack removes the native GitHub Stack containing pullRequest.
// GitHub's Stacks API has no endpoint that drops a single pull request, so
// unstacking the whole resource is the only way to free a PR's base branch.
func dissolveGitHubStack(ctx context.Context, deps Deps, pullRequest git.PRNumber) error {
	client, err := deps.requireGitHub()
	if err != nil {
		return err
	}
	stackClient, ok := client.(github.StackClient)
	if !ok {
		return errors.New("GitHub Stack API is unavailable for this client")
	}

	remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
	defer cancel()

	stack, err := stackClient.FindStackByPullRequest(remoteCtx, pullRequest)
	if err != nil {
		return err
	}
	if stack == nil {
		return fmt.Errorf("pull request %d is not in a native GitHub Stack", pullRequest)
	}
	remainingPRs, err := stackClient.UnstackStack(remoteCtx, stack.Number)
	if err != nil {
		return err
	}
	if len(remainingPRs) == 0 {
		return nil
	}

	// GitHub refuses to unstack merged or queued pull requests, so a stack that
	// outlived one of its members never dissolves outright — and after any
	// member merges, that is the normal state. What actually gates the base
	// change is whether *this* pull request is still stacked, not whether the
	// stack is empty: the leftovers belong to PRs that have already landed.
	remaining, err := stackClient.FindStackByPullRequest(remoteCtx, pullRequest)
	if err != nil {
		return err
	}
	if remaining != nil {
		return fmt.Errorf("GitHub Stack #%d still holds pull request %d, which is merged or queued to merge", remaining.Number, pullRequest)
	}
	return nil
}

// buildStackSnapshot captures the stack relationships and metadata that submit
// adapters need for rendering.
func buildStackSnapshot(
	nav engine.StackNavigator,
	branches []engine.Branch,
	currentBranchName string,
	trunkBranchName string,
	fixedMap map[string]bool,
	scopeMap map[string]string,
	worktreeMap map[string]engine.WorktreePath,
) StackSnapshot {
	parentMap := make(map[string]string, len(branches))
	branchNames := make([]string, len(branches))
	for i, branch := range branches {
		branchName := branch.Name()
		branchNames[i] = branchName
		parentMap[branchName] = resolveSubmitParent(nav, branch).Name()
	}

	return StackSnapshot{
		Branches:      branchNames,
		CurrentBranch: currentBranchName,
		TrunkBranch:   trunkBranchName,
		ParentMap:     parentMap,
		FixedMap:      fixedMap,
		ScopeMap:      scopeMap,
		WorktreeMap:   worktreeMap,
	}
}

// submitBranch creates or updates the PR for a single branch. The branch has
// already been pushed as part of the batched push in Action; pushResults carries
// that branch's push outcome.
func submitBranch(ctx context.Context, deps Deps, info Info, opts Options, handler Handler, pushResults map[string]error) error {
	handler.OnEvent(BranchProgressEvent{
		BranchName: info.BranchName,
		Status:     StatusSubmitting,
	})

	if err := pushResults[info.BranchName]; err != nil {
		if errors.Is(err, git.ErrStaleRemoteInfo) {
			err = fmt.Errorf("force-with-lease push of %s failed due to external changes to the remote branch. If you are collaborating on this stack, try 'stackit sync' to pull in changes. Alternatively, use the --force option to bypass the stale info warning", info.BranchName)
		}
		handler.OnEvent(BranchProgressEvent{
			BranchName: info.BranchName,
			Status:     StatusError,
			Error:      err,
		})
		return err
	}

	var prURL string
	var err error
	if info.Action == engine.SubmitActionCreate {
		prURL, err = createPullRequestQuiet(ctx, deps, info, handler)
	} else {
		prURL, err = updatePullRequestQuiet(ctx, deps, info, opts, handler)
	}

	if err != nil {
		handler.OnEvent(BranchProgressEvent{
			BranchName: info.BranchName,
			Status:     StatusError,
			Error:      err,
		})
		return err
	}

	handler.OnEvent(BranchProgressEvent{
		BranchName: info.BranchName,
		Status:     StatusDone,
		URL:        prURL,
	})

	// Open in browser if requested (via flag or config)
	shouldOpenBrowser := false
	if prURL != "" {
		// Explicit flags take precedence
		if opts.View || opts.Web {
			shouldOpenBrowser = true
		} else {
			// Check config setting
			switch opts.ConfigWeb {
			case "always":
				shouldOpenBrowser = true
			case "created":
				shouldOpenBrowser = info.Action == engine.SubmitActionCreate
			}
		}
	}

	if shouldOpenBrowser {
		if err := browser.Open(prURL); err != nil {
			deps.Out.Debug("Failed to open browser: %v", err)
		}
	}

	return nil
}

// infoNames returns the branch names of a submission plan, in plan order.
func infoNames(infos []Info) []string {
	names := make([]string, len(infos))
	for i, info := range infos {
		names[i] = info.BranchName
	}
	return names
}

// submittedBranches collects the branches whose PR write landed. Updates are
// submitted in parallel, so recording them needs a lock.
type submittedBranches struct {
	mu   sync.Mutex
	list []string
}

func newSubmittedBranches(capacity int) *submittedBranches {
	return &submittedBranches{list: make([]string, 0, capacity)}
}

func (s *submittedBranches) add(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, name)
}

func (s *submittedBranches) names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.list)
}

// pushSubmittedBranches pushes every branch that needs it in a single git
// invocation and returns a per-branch result map (nil entry = success). A branch
// already in sync with the remote is skipped (unless --force) to avoid a
// spurious "cannot lock ref: reference already exists" rejection, and is absent
// from the map — callers treat a missing entry as success. remoteStatuses is the
// batched snapshot read once in Action, so building the push specs hits no
// network per branch.
func pushSubmittedBranches(ctx context.Context, deps Deps, opts Options, infos []Info, remote string, remoteStatuses engine.BranchRemoteStatuses, handler Handler) map[string]error {
	forceWithLease := !opts.Force

	specs := make([]git.PushSpec, 0, len(infos))
	for _, info := range infos {
		branch := deps.Engine.GetBranch(info.BranchName)
		status := remoteStatuses.ForBranch(branch)
		if forceWithLease && status.Matches() {
			continue
		}
		specs = append(specs, git.PushSpec{
			BranchName:        info.BranchName,
			ExpectedRemoteSHA: status.RemoteSha,
		})
	}

	if len(specs) == 0 {
		return map[string]error{}
	}

	handler.OnEvent(PushEvent{BranchCount: len(specs)})
	defer handler.OnEvent(PushEvent{BranchCount: len(specs), Completed: true})

	pushOpts := git.PushOptions{Force: opts.Force, NoVerify: !deps.Verify}
	results := deps.Engine.PushBranches(ctx, remote, specs, pushOpts)
	retryRewrittenToSameContent(ctx, deps, remote, results, pushOpts, handler)
	return results
}

// retryRewrittenToSameContent re-pushes branches whose lease was lost to a
// remote rewrite that left the content unchanged. When the bottom PR of a
// native GitHub Stack merges, GitHub rebases the rest of the stack onto trunk
// itself, racing the restack-and-push that merge drain runs for the same
// branches. The lease then fails even though nothing anyone wrote would be
// lost. Each retry is leased on the exact remote tip whose tree was compared,
// so a branch that changes again in between is still refused.
//
// The files match, but commit metadata on the remote (message, sign-off,
// author) is replaced, so each successful retry is reported as a branch
// warning. It goes through the handler, not deps.Out: --json stdout must stay
// one JSON document, and the TUI drops direct console writes while it runs.
func retryRewrittenToSameContent(ctx context.Context, deps Deps, remote string, results git.PushResults, pushOpts git.PushOptions, handler Handler) {
	var stale []string
	for branchName, err := range results {
		if errors.Is(err, git.ErrStaleRemoteInfo) {
			stale = append(stale, branchName)
		}
	}
	if len(stale) == 0 {
		return
	}

	sameContent := deps.Engine.RemoteTipsWithSameTree(ctx, remote, stale)
	if len(sameContent) == 0 {
		return
	}
	retries := make([]git.PushSpec, 0, len(sameContent))
	for branchName, remoteSHA := range sameContent {
		retries = append(retries, git.PushSpec{
			BranchName:        branchName,
			LeaseMode:         git.PushLeaseExplicit,
			ExpectedRemoteSHA: remoteSHA,
		})
	}
	retried := deps.Engine.PushBranches(ctx, remote, retries, pushOpts)
	maps.Copy(results, retried)
	for _, spec := range retries {
		if retried[spec.BranchName] != nil {
			continue
		}
		handler.OnEvent(BranchWarningEvent{
			BranchName: spec.BranchName,
			Warning:    fmt.Sprintf("remote was rewritten with identical content (%s); replaced it with your local commits", git.ShortRevision(spec.ExpectedRemoteSHA, 0)),
		})
	}
}

// createPullRequestQuiet creates a new pull request without logging
func createPullRequestQuiet(ctx context.Context, deps Deps, submissionInfo Info, handler Handler) (string, error) {
	eng := deps.Engine

	// If body is empty, try to generate one from commits
	bodyToCreate := submissionInfo.Metadata.Body
	if bodyToCreate == "" {
		branch := eng.GetBranch(submissionInfo.BranchName)
		generatedBody, genErr := GetPRBody(ctx, branch, false, "")
		if genErr == nil && generatedBody != "" {
			bodyToCreate = generatedBody
		}
	}
	createOpts := github.CreatePROptions{
		Title:         submissionInfo.Metadata.Title,
		Body:          bodyToCreate,
		Head:          submissionInfo.Head,
		Base:          submissionInfo.Base,
		Draft:         submissionInfo.Metadata.IsDraft,
		Reviewers:     submissionInfo.Metadata.Reviewers,
		TeamReviewers: submissionInfo.Metadata.TeamReviewers,
		Labels:        submissionInfo.Metadata.Labels,
		Assignees:     submissionInfo.Metadata.Assignees,
	}
	prResult, err := deps.GitHub().CreatePullRequest(ctx, createOpts)
	if err != nil {
		return "", fmt.Errorf("failed to create PR for %s: %w", submissionInfo.BranchName, err)
	}

	// Surface any warnings from PR creation (e.g., failed to add labels/assignees)
	for _, warning := range prResult.Warnings {
		handler.OnEvent(BranchWarningEvent{BranchName: submissionInfo.BranchName, Warning: warning})
	}

	// Update PR info
	prNumber := prResult.Number
	prURL := prResult.HTMLURL
	branch := eng.GetBranch(submissionInfo.BranchName)
	// Use bodyToCreate (the body that was actually sent) instead of submissionInfo.Metadata.Body
	// This ensures local state matches what's on GitHub
	if err := eng.UpsertPrInfo(ctx, branch, engine.NewPrInfo(engine.PrInfoFields{
		Number:  &prNumber,
		Title:   submissionInfo.Metadata.Title,
		Body:    bodyToCreate,
		State:   git.PRStateOpen,
		Base:    submissionInfo.Base,
		URL:     prURL,
		IsDraft: submissionInfo.Metadata.IsDraft,
	}).WithLockReason(branch.LockReason()).WithBaseSHA(submissionInfo.BaseSHA)); err != nil {
		deps.Out.Debug("Failed to store local PR info for %s: %v", submissionInfo.BranchName, err)
	}

	return prURL, nil
}

// updatePullRequestQuiet updates an existing pull request without logging
func updatePullRequestQuiet(ctx context.Context, deps Deps, submissionInfo Info, opts Options, handler Handler) (string, error) {
	eng := deps.Engine

	// Check if base changed
	branch := eng.GetBranch(submissionInfo.BranchName)
	prInfo, _ := branch.PrInfo()
	baseChanged := prInfo != nil && prInfo.Base() != submissionInfo.Base

	// Detect stale base.sha: base branch name is the same but the parent was rewritten
	// (rebased/force-pushed) since the last submit. GitHub retains the old parent tip SHA
	// in base.sha, causing the child PR to show the parent's tip commit in its diff. A
	// fast-forward of the parent does NOT make base.sha stale, so only treat it as stale
	// when the stored BaseSHA is no longer an ancestor of the current parent tip. Fix by
	// temporarily changing the PR base to trunk before setting it back to the actual
	// parent — this forces GitHub to recompute base.sha to the current parent tip.
	parentRewritten := false
	if !baseChanged && prInfo != nil && prInfo.BaseSHA() != "" && prInfo.BaseSHA() != submissionInfo.BaseSHA {
		isAncestor, err := eng.IsAncestor(ctx, prInfo.BaseSHA(), submissionInfo.BaseSHA)
		parentRewritten = err == nil && !isAncestor
	}
	baseSHAStale := baseSHAIsStale(prInfo, submissionInfo, eng.Trunk().Name(), parentRewritten)

	updateOpts := github.UpdatePROptions{
		Title:           &submissionInfo.Metadata.Title,
		Reviewers:       submissionInfo.Metadata.Reviewers,
		TeamReviewers:   submissionInfo.Metadata.TeamReviewers,
		Labels:          submissionInfo.Metadata.Labels,
		Assignees:       submissionInfo.Metadata.Assignees,
		MergeWhenReady:  &opts.MergeWhenReady,
		RerequestReview: opts.RerequestReview,
	}

	// An explicitly regenerated empty body clears old text; ordinary submits
	// preserve the existing body when there is no replacement.
	if submissionInfo.Metadata.Body != "" || opts.regenerate() {
		updateOpts.Body = &submissionInfo.Metadata.Body
	}

	// Only update draft status if it's explicitly set via flags
	if opts.Draft || opts.Publish {
		updateOpts.Draft = &submissionInfo.Metadata.IsDraft
	}

	// Before updating the base, check if there are commits between the new base and head
	// GitHub will reject the update if there are no commits between them
	baseToStore := submissionInfo.Base
	if baseChanged {
		baseUpdated := false
		// Only update base if there are commits between base and head
		if submissionInfo.BaseSHA != submissionInfo.HeadSHA {
			// Check if there are actually commits between base and head
			branch := eng.GetBranch(submissionInfo.BranchName)
			commits, err := branch.CommitIDs(ctx)
			if err == nil && len(commits) > 0 {
				// There are commits, safe to update base
				updateOpts.Base = &submissionInfo.Base
				baseUpdated = true
			}
			// If no commits or error, skip base update to avoid GitHub 422 error
		}
		// If base SHA equals head SHA, skip base update (no commits between them)

		if !baseUpdated && prInfo != nil {
			// If we skipped the update, keep the existing base in our local cache
			// so it reflects what is actually on GitHub.
			baseToStore = prInfo.Base()
		}
	}

	// When the parent was rewritten (stale base.sha), temporarily retarget the PR
	// to trunk and then back to the actual parent. GitHub recomputes base.sha on each
	// base change, so the second change sets it to the current parent tip.
	retargetedToTrunk := false
	// GitHub rejects any base change for a PR in a native GitHub Stack, so the
	// refresh can never succeed there. Recording it as failed would repeat the
	// rejected PATCH on every later submit for as long as the PR is stacked.
	baseManagedByStack := false
	if baseSHAStale {
		trunkOpts := github.UpdatePROptions{Base: new(eng.Trunk().Name())}
		if _, err := deps.GitHub().UpdatePullRequest(ctx, *submissionInfo.PRNumber, trunkOpts); err != nil {
			if github.IsStackBaseConflict(err) {
				baseManagedByStack = true
			} else {
				deps.Out.Debug("Failed to refresh stale base.sha for %s: %v", submissionInfo.BranchName, err)
			}
		} else {
			// The main update below will set it back to the actual parent, causing GitHub
			// to recompute base.sha to the current parent tip.
			updateOpts.Base = &submissionInfo.Base
			retargetedToTrunk = true
		}
	}

	updateWarnings, err := deps.GitHub().UpdatePullRequest(ctx, *submissionInfo.PRNumber, updateOpts)
	if err != nil && github.IsStackBaseConflict(err) {
		// The branch was reparented locally (move, reorder, sync past a merged
		// parent), so the native GitHub Stack recorded for it no longer describes
		// the chain — and GitHub refuses base changes while the PR is in one.
		// Dissolve it; the stack sync at the end of submit rebuilds it from the
		// current chain. Without this the user is stuck: no stackit command can
		// retarget the PR, and the stack cannot be repaired from the GitHub UI.
		if dissolveErr := dissolveGitHubStack(ctx, deps, *submissionInfo.PRNumber); dissolveErr != nil {
			deps.Out.Debug("Failed to dissolve native GitHub Stack for %s: %v", submissionInfo.BranchName, dissolveErr)
			// The GitHub error that follows only says the base cannot change
			// while the PR is in a Stack. Say that the recovery was attempted
			// and why it did not work, or the failure looks unexplained.
			handler.OnEvent(BranchWarningEvent{
				BranchName: submissionInfo.BranchName,
				Warning:    fmt.Sprintf("could not dissolve the native GitHub Stack to retarget the base: %v", dissolveErr),
			})
		} else {
			handler.OnEvent(BranchWarningEvent{
				BranchName: submissionInfo.BranchName,
				Warning:    "dissolved the native GitHub Stack so the pull request base could be retargeted",
			})
			updateWarnings, err = deps.GitHub().UpdatePullRequest(ctx, *submissionInfo.PRNumber, updateOpts)
		}
	}
	if err != nil {
		if retargetedToTrunk {
			// The PR is currently targeting trunk from the base.sha refresh above; restore
			// the real parent so a failed update doesn't strand it showing the full stack diff.
			rollbackOpts := github.UpdatePROptions{Base: &submissionInfo.Base}
			if _, rollbackErr := deps.GitHub().UpdatePullRequest(ctx, *submissionInfo.PRNumber, rollbackOpts); rollbackErr != nil {
				deps.Out.Debug("Failed to restore PR base for %s after update error: %v", submissionInfo.BranchName, rollbackErr)
			}
		}
		return "", fmt.Errorf("failed to update PR for %s: %w", submissionInfo.BranchName, err)
	}

	// Surface any warnings from PR update (e.g., failed to add labels/assignees)
	for _, warning := range updateWarnings {
		handler.OnEvent(BranchWarningEvent{BranchName: submissionInfo.BranchName, Warning: warning})
	}

	// If the base.sha refresh was needed but failed, keep the previously stored BaseSHA
	// so the next submit detects the rewrite again and retries the refresh. Storing the
	// current tip would make the stale diff permanent.
	baseSHAToStore := submissionInfo.BaseSHA
	if baseSHAStale && !retargetedToTrunk && !baseManagedByStack {
		baseSHAToStore = prInfo.BaseSHA()
	}

	// Get PR URL
	prInfo, _ = branch.PrInfo()
	var prURL string
	if prInfo != nil && prInfo.URL() != "" {
		prURL = prInfo.URL()
	} else {
		// Get from GitHub
		prResult, err := deps.GitHub().GetPullRequestByBranch(ctx, submissionInfo.BranchName)
		if err == nil && prResult != nil {
			prURL = prResult.HTMLURL
		}
	}

	if err := eng.UpsertPrInfo(ctx, branch, engine.NewPrInfo(engine.PrInfoFields{
		Number:  submissionInfo.PRNumber,
		Title:   submissionInfo.Metadata.Title,
		Body:    submissionInfo.Metadata.Body,
		State:   git.PRStateOpen,
		Base:    baseToStore,
		URL:     prURL,
		IsDraft: submissionInfo.Metadata.IsDraft,
	}).WithLockReason(branch.LockReason()).WithBaseSHA(baseSHAToStore)); err != nil {
		deps.Out.Debug("Failed to store local PR info for %s: %v", submissionInfo.BranchName, err)
	}

	return prURL, nil
}

// baseSHAIsStale reports whether GitHub's stored base.sha for an existing PR is stale
// and needs the trunk-and-back retarget to be refreshed. It is stale only when the base
// branch name is unchanged but the parent was rewritten (rebased/force-pushed) since the
// last submit — a fast-forward of the parent keeps GitHub's base.sha valid.
// parentRewritten is whether the stored BaseSHA is no longer an ancestor of the current
// parent tip.
func baseSHAIsStale(prInfo *engine.PrInfo, info Info, trunkName string, parentRewritten bool) bool {
	if prInfo == nil || prInfo.BaseSHA() == "" {
		return false
	}
	// A base branch name change is handled by the regular base update, which already
	// makes GitHub recompute base.sha.
	if prInfo.Base() != info.Base {
		return false
	}
	if info.Base == trunkName {
		return false
	}
	// An empty child (no commits between parent and head) can't be retargeted back to
	// its parent — GitHub rejects base updates with no commits between base and head,
	// which would strand the PR targeting trunk.
	if info.BaseSHA == info.HeadSHA {
		return false
	}
	return prInfo.BaseSHA() != info.BaseSHA && parentRewritten
}

// pushMetadataRefs pushes metadata refs for submitted branches to remote
func pushMetadataRefs(ctx context.Context, deps Deps, branches engine.Branches) error {
	if len(branches) == 0 {
		return nil
	}

	eng := deps.Engine

	branchNames := branches.Names()

	if err := eng.BatchSetLastModifiedBy(ctx, branchNames); err != nil {
		return fmt.Errorf("failed to update metadata: %w", err)
	}

	if err := eng.PrepareRemoteMetadataPush(ctx); err != nil {
		return fmt.Errorf("remote does not support metadata refs (GitHub compatibility check failed): %w", err)
	}

	// Push metadata refs
	if err := eng.PushMetadataForBranches(ctx, branchNames); err != nil {
		// Check if this looks like a race condition (concurrent push)
		if isRaceConditionError(err) {
			return fmt.Errorf("metadata push rejected due to concurrent changes by another user. Run 'st sync' to pull the latest metadata, then retry: %w", err)
		}
		return fmt.Errorf("failed to push metadata refs: %w", err)
	}

	// Push stack metadata refs for any stacks that have branches being submitted
	stackIDs := eng.GetStackIDsForBranches(branches)
	if len(stackIDs) > 0 {
		if err := eng.PushStackMetadata(ctx, stackIDs); err != nil {
			deps.Out.Debug("Failed to push stack metadata refs: %v", err)
			// Non-fatal: stack metadata push failure shouldn't fail the submit
		}
	}

	return nil
}

// isRaceConditionError checks if an error indicates a race condition during push
func isRaceConditionError(err error) bool {
	if err == nil {
		return false
	}
	errStr := err.Error()
	// Git push rejection messages that indicate concurrent changes
	return strings.Contains(errStr, "rejected") &&
		(strings.Contains(errStr, "non-fast-forward") ||
			strings.Contains(errStr, "fetch first") ||
			strings.Contains(errStr, "needs force") ||
			strings.Contains(errStr, "updates were rejected"))
}

// overlaySentContent replaces fetched PR content with the text this submit just
// wrote. The footer pass rebuilds each body from what it reads; if GitHub
// serves a read from before the regenerated update, that pass would otherwise
// write the old description back with a fresh footer.
func overlaySentContent(current map[git.PRNumber]github.PRContent, infos []Info) {
	for _, info := range infos {
		if info.Action != engine.SubmitActionUpdate || info.PRNumber == nil || info.Metadata == nil {
			continue
		}
		current[*info.PRNumber] = github.PRContent{Title: info.Metadata.Title, Body: info.Metadata.Body}
	}
}

// regenerate reports whether this submit replaces PR text from commits.
func (o Options) regenerate() bool { return o.Text == PRTextRegenerate }

// editTitle and editBody fold the --edit/--no-edit flag family into the one
// per-field decision PreparePRMetadata needs: a field is prompted for when it
// is asked for specifically or by --edit (unless --no-edit), and never when
// its own --no-edit-* flag is set.
func (o Options) editTitle() bool { return !o.NoEditTitle && (o.EditTitle || o.editAll()) }
func (o Options) editBody() bool  { return !o.NoEditDescription && (o.EditDescription || o.editAll()) }
func (o Options) editAll() bool   { return o.Edit && !o.NoEdit }

// composeRegeneratedBodies turns each regenerated update's editable text into
// the full body to send, generated sections included. Regeneration replaces
// the whole body, so without this a locked PR would lose its lock banner
// whenever the footer pass does not run (submit.footer=false, or a failed
// update), and every regenerated PR would need a second write for its footer.
// With footers off, the body gets only the lock banner: the stack section is
// that pass's to maintain.
//
// Creates are left alone: their stack footer needs PR numbers that do not
// exist until the create, so the footer pass adds it afterwards.
func composeRegeneratedBodies(ctx context.Context, deps Deps, opts Options, infos []Info) {
	navOpts := pr.NavigationOptions{Location: config.NavigationLocationNone}
	if opts.SubmitFooter {
		navOpts = deps.PRSync.Nav
	}
	for _, info := range infos {
		if info.Action == engine.SubmitActionUpdate && info.Metadata != nil {
			info.Metadata.Body = pr.ComposeBody(ctx, info.Metadata.Body, info.BranchName, deps.Engine, navOpts)
		}
	}
}
