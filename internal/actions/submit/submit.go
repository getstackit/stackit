// Package submit provides functionality for submitting stacked branches as pull requests.
package submit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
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

// baseRestoreTimeout bounds putting a PR's base back after a failed update,
// which runs even when the submit was canceled.
const baseRestoreTimeout = 10 * time.Second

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
	// VerifiedHeads pins a drain that adopted a native GitHub restack.
	VerifiedHeads        engine.RevisionMap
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

// Action is the error-only adapter for interactive and nested commands.
func Action(ctx context.Context, deps Deps, opts Options, handler Handler) error {
	_, err := Run(ctx, deps, opts, handler)
	return err
}

// Run returns the final result even when only some PRs were written.
// A nil observer requests non-interactive operation without progress.
func Run(ctx context.Context, deps Deps, opts Options, observer Handler) (Result, error) {
	run := newSubmission(observer)
	err := run.execute(ctx, deps, opts)
	if err != nil {
		run.result.Outcome = OutcomeFailed
		run.result.Error = err.Error()
	}
	if err != nil || run.result.Outcome == OutcomeCanceled {
		for i := range run.result.Branches {
			b := &run.result.Branches[i]
			if b.Status == string(StatusPending) {
				b.Status = string(StatusSkipped)
				b.SkipReason = "Submit stopped before this PR was written"
			}
		}
	}
	return run.result, err
}

type submitPlan struct {
	branches   engine.Branches
	infos      []Info
	empty      map[string]bool
	remote     engine.BranchRemoteStatuses
	native     nativeStackSyncPlan
	nativeMode nativeStackSyncMode
}

func (handler *submission) execute(ctx context.Context, deps Deps, opts Options) error {
	start := time.Now()
	target, err := handler.resolveTarget(ctx, deps, opts)
	if err != nil || target == "" {
		return err
	}
	// Tracking can change the stack. Capture selection and display together
	// only after the target is tracked.
	graph := deps.Engine.Graph(ctx, engine.SortStrategyAlphabetical)
	branches := getBranchesToSubmit(graph, deps.Engine.GetBranch(target), opts.StackRange)
	if len(branches) == 0 {
		if opts.Branch == "" && target == graph.TrunkName() {
			handler.complete(CompletionEvent{
				Outcome: OutcomeOnTrunk,
				Message: fmt.Sprintf("You're on %s — nothing to submit from here.", target),
			})
		} else {
			handler.complete(CompletionEvent{Outcome: OutcomeNothingToSubmit, Message: "No branches to submit"})
		}
		return nil
	}
	// Reserve rows before validation so that a pruned subtree or an early
	// failure still has one outcome per selected branch in the original order.
	for _, b := range branches {
		handler.branch(b.Name()).Status = string(StatusPending)
	}
	deps.Log.Info("submit started branchCount=%v dryRun=%v", len(branches), opts.DryRun)
	topology := graph.Snapshot()
	if err := displayAndRestack(ctx, deps, opts, handler, branches, topology); err != nil {
		return err
	}
	plan, err := preparePlan(ctx, deps, opts, handler, branches, graph)
	if err != nil {
		return err
	}
	if opts.DryRun {
		handler.complete(CompletionEvent{Outcome: OutcomeDryRun, Message: "Dry run complete"})
		return nil
	}
	if len(plan.infos) == 0 {
		return handler.finishUpToDate(ctx, deps, plan, start)
	}
	confirmed, err := plan.confirm(opts, handler)
	if err != nil {
		return fmt.Errorf("confirmation canceled: %w", err)
	}
	if !confirmed {
		handler.complete(CompletionEvent{Outcome: OutcomeCanceled, Message: "Submit canceled"})
		return nil
	}
	if err := handler.writePRs(ctx, deps, opts, plan); err != nil {
		return err
	}
	err = plan.finalize(ctx, deps, opts, handler)
	// Finish all PR and metadata writes before any PR can auto-merge.
	if err == nil && opts.MergeWhenReady {
		err = enableAutoMerge(ctx, deps, handler, plan.infos, handler.resultSnapshot())
	}
	if err != nil {
		handler.complete(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
		return err
	}
	deps.Log.Info("submit completed branchCount=%v", len(plan.branches))
	handler.complete(CompletionEvent{Outcome: OutcomeComplete, Message: "Submit complete", Duration: time.Since(start)})
	return nil
}

func (handler *submission) resolveTarget(ctx context.Context, deps Deps, opts Options) (string, error) {
	if opts.Draft && opts.Publish {
		return "", errors.New("can't use both --publish and --draft flags in one command")
	}
	eng := deps.Engine
	name, err := actions.ResolveBranchName(ctx, eng, opts.Branch)
	if err != nil {
		return "", err
	}
	targetBranch := eng.GetBranch(name)

	// Check if target branch is untracked
	if !targetBranch.IsTracked() && !targetBranch.IsTrunk() {
		branchName := targetBranch.Name()
		if !handler.IsInteractive() {
			// Non-interactive: inform and exit gracefully
			deps.Out.Info("Branch %s is not tracked by stackit.", branchName)
			deps.Out.Tip("Run 'stackit track' to track this branch, then try again.")
			handler.complete(CompletionEvent{Outcome: OutcomeNothingToSubmit, Message: "Branch not tracked"})
			return "", nil
		}

		// Interactive: prompt to track
		message := fmt.Sprintf("Branch %s is not tracked. Track it with %s as parent?",
			branchName, eng.Trunk().Name())
		shouldTrack, err := handler.Confirm(message, true)
		if err != nil {
			return "", err
		}
		if !shouldTrack {
			deps.Out.Info("Skipping. Use 'stackit track --parent <branch>' for a different parent.")
			handler.complete(CompletionEvent{Outcome: OutcomeNothingToSubmit, Message: "Tracking declined"})
			return "", nil
		}

		// Track the branch
		if err := eng.TrackBranch(ctx, branchName, eng.Trunk().Name()); err != nil {
			return "", fmt.Errorf("failed to track branch: %w", err)
		}
		deps.Out.Info("Tracked %s with parent %s.", branchName, eng.Trunk().Name())
	}

	return name, nil
}

func displayAndRestack(ctx context.Context, deps Deps, opts Options, handler Handler, branchObjs engine.Branches, topology *engine.StackSnapshot) error {
	eng := deps.Engine
	branches := branchObjs.Names()
	// Resolve up-to-date status for every branch in one batched parent-revision
	// read rather than a per-branch IsBranchUpToDate() (each of which shells a
	// separate `git rev-parse` for the parent).
	statuses := eng.ReadBranchStatuses(ctx, branchObjs)

	fixedMap := make(map[string]bool)
	parentMap := make(map[string]string, len(branches))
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
		facts, _ := topology.Branch(branchName)
		scopeMap[branchName] = facts.Scope.String()
		parentMap[branchName] = topology.PRBase(branchName)

		// Check if this branch belongs to a stack with a managed worktree.
		stackRoot := topology.StackRoot(branchName)
		if path, ok := worktreeByStackRoot[stackRoot]; ok {
			worktreeMap[branchName] = path
		}
	}

	handler.OnEvent(StackDisplayEvent{Stack: StackSnapshot{
		Branches: branches, CurrentBranch: topology.CurrentBranch(), TrunkBranch: topology.TrunkName(),
		ParentMap: parentMap, FixedMap: fixedMap, ScopeMap: scopeMap, WorktreeMap: worktreeMap,
	}})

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

	return nil
}

func preparePlan(ctx context.Context, deps Deps, opts Options, handler *submission, selected engine.Branches, graph *engine.StackGraph) (*submitPlan, error) {
	eng := deps.Engine
	nativeStackMode := nativeStackSyncModeFor(deps.Config, opts)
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
			remoteStatusCh <- eng.ReadBranchRemoteStatuses(remoteCtx, selected)
		}()
	}

	names := selected.Names()
	refreshed, err := refreshPRInfo(ctx, deps, names)
	if err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}
	// Validation, native chain selection and revision planning share one
	// topology. Neither a restack nor a metadata refresh may reuse old facts.
	if opts.Restack || refreshed {
		graph = eng.Graph(ctx, engine.SortStrategyAlphabetical)
	}
	branches, err := handler.validateBaseRevisions(ctx, names, eng, graph.Snapshot(), deps.Out)
	if err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}
	warnMergedOrClosedBranches(branches, eng, deps.Out)
	branchObjs := engine.BranchesFromNames(eng, branches)
	// Resolve native Stack chains from the final branch list. Submit validation
	// can prune stale descendants, so resolving earlier could let a one-PR list
	// perform normal PR writes before an explicitly requested native Stack
	// creation fails.
	var nativeStackPlan nativeStackSyncPlan
	if nativeStackMode != nativeStackSyncDisabled {
		var err error
		nativeStackPlan, err = planNativeStackSync(deps.Config, graph, branchObjs)
		if err != nil {
			if nativeStackMode.IsExplicit() {
				return nil, err
			}
			// Configured sync is best-effort. Failing here would break every
			// multi-branch submit for a team whose .stackit.yaml enables the
			// key without stack.shape=linear, including submits nested inside
			// merge and lock.
			handler.OnEvent(GitHubStackSkippedEvent{Reason: err.Error()})
		} else {
			if nativeStackMode.IsExplicit() && len(nativeStackPlan.Skipped) > 0 {
				return nil, nativeStackPlan.Skipped[0].Reason
			}
			if !nativeStackMode.IsExplicit() {
				for _, skipped := range nativeStackPlan.Skipped {
					handler.OnEvent(GitHubStackSkippedEvent{Reason: skipped.Error()})
				}
			}
			if nativeStackMode.IsExplicit() && !nativeStackPlan.HasEligibleChains() {
				return nil, errors.New("a GitHub Stack requires at least two pull requests")
			}
		}
	}

	var remoteStatuses engine.BranchRemoteStatuses
	if remoteStatusCh != nil {
		remoteStatuses = <-remoteStatusCh
		for name, tip := range opts.VerifiedHeads {
			status := remoteStatuses[name]
			if !status.Matches() || status.RemoteSha != tip {
				return nil, fmt.Errorf("branch %s changed after verifying the remote restack", name)
			}
		}
	}

	// Branches with no commits still submit (an empty PR can be a placeholder),
	// but the plan flags them and interactive runs confirm first.
	emptyMap := eng.BatchIsBranchEmpty(ctx, branches)

	// Prepare branches for submit (show planning phase with current indicator)
	submissionInfos, err := prepareBranchesForSubmit(ctx, deps, branchObjs, opts, graph.Snapshot(), remoteStatuses, emptyMap, handler)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare branches: %w", err)
	}
	handler.OnEvent(PlanningCompleteEvent{})

	return &submitPlan{
		branches: branchObjs, infos: submissionInfos, empty: emptyMap,
		remote: remoteStatuses, native: nativeStackPlan, nativeMode: nativeStackMode,
	}, nil
}

func (handler *submission) finishUpToDate(ctx context.Context, deps Deps, plan *submitPlan, start time.Time) error {
	if plan.native.HasEligibleChains() {
		if err := publishGitHubStackMetadata(ctx, deps, plan.native.Eligible, handler); err != nil {
			if plan.nativeMode.IsExplicit() {
				handler.complete(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
				return fmt.Errorf("PRs are already up to date, but creating native GitHub Stack metadata failed: %w", err)
			}
			handler.OnEvent(GitHubStackSkippedEvent{Reason: err.Error()})
			handler.complete(CompletionEvent{Outcome: OutcomeUpToDate, Message: "All PRs up to date"})
			return nil
		}
		handler.complete(CompletionEvent{Outcome: OutcomeComplete, Message: "GitHub Stack metadata submitted", Duration: time.Since(start)})
		return nil
	}
	handler.complete(CompletionEvent{Outcome: OutcomeUpToDate, Message: "All PRs up to date"})
	return nil
}

func (p *submitPlan) confirm(opts Options, handler Handler) (bool, error) {
	if opts.Confirm {
		return handler.Confirm(confirmPrompt(p.infos), true)
	}
	if !handler.IsInteractive() {
		return true, nil
	}
	emptyCount := 0
	for _, info := range p.infos {
		if p.empty[info.BranchName] {
			emptyCount++
		}
	}
	if emptyCount > 0 {
		message := fmt.Sprintf("%d branches have no commits — submit anyway?", emptyCount)
		if emptyCount == 1 {
			message = "1 branch has no commits — submit anyway?"
		}

		return handler.Confirm(message, true)
	}
	return true, nil
}

func (handler *submission) writePRs(ctx context.Context, deps Deps, opts Options, plan *submitPlan) error {
	eng := deps.Engine
	submissionInfos := plan.infos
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
	pushResults := pushSubmittedBranches(ctx, deps, opts, submissionInfos, remote, plan.remote, handler)

	// New stacks submit one at a time so PR numbers come out in stack order;
	// updates to existing PRs run in parallel.
	workers := 0
	if allCreates {
		workers = 1
	}
	submitErr := workpool.RunAll(submissionInfos, workers, func(info Info) error {
		var url string
		err := ctx.Err()
		if err == nil {
			url, err = submitBranch(ctx, deps, &info, opts, handler, pushResults)
		}
		handler.finishBranch(info.BranchName, info.PRNumber, url, err)
		return err
	})

	// Clear the marker only for branches whose PR write landed. Anything left
	// marked is retried by the next submit.
	if err := eng.ClearBranchesSubmitPending(ctx, handler.result.Submitted()); err != nil {
		deps.Out.Debug("Failed to clear pending submit: %v", err)
	}

	if submitErr != nil {
		handler.complete(CompletionEvent{Outcome: OutcomeFailed, Message: msgSubmitFailed})
		return submitErr
	}

	return nil
}

func (p *submitPlan) finalize(ctx context.Context, deps Deps, opts Options, handler Handler) error {
	branches := p.branches.Names()
	// Update PR body footers with per-branch progress. Fetch every PR's current
	// content in one GraphQL query up front (instead of a GET per branch), then
	// apply each footer/title update in parallel.
	if opts.SubmitFooter {
		// The earlier plan predates the PR writes. Newly assigned numbers
		// must be visible to every footer in this batch.
		navigation := pr.NewNavigation(ctx, deps.Engine, branches)
		prContent := deps.PRSync.FetchContent(ctx, branches)
		if opts.regenerate() {
			overlaySentContent(prContent, p.infos)
		}
		workpool.Run(branches, func(name string) {
			handler.OnEvent(BranchProgressEvent{
				BranchName: name,
				Status:     StatusSyncing,
			})
			deps.PRSync.UpdateBranch(ctx, name, prContent, navigation)
			handler.OnEvent(BranchProgressEvent{
				BranchName: name,
				Status:     StatusDone,
			})
		})
	}

	// Push metadata refs for successfully submitted branches
	if err := pushMetadataRefs(ctx, deps, p.branches); err != nil {
		return fmt.Errorf("failed to push metadata to remote: %w. Your PRs were created/updated successfully, but metadata sync failed. Run 'st sync' and try submitting again", err)
	}

	if p.native.HasEligibleChains() {
		if err := publishGitHubStackMetadata(ctx, deps, p.native.Eligible, handler); err != nil {
			if p.nativeMode.IsExplicit() {
				return fmt.Errorf("PRs were submitted successfully, but creating native GitHub Stack metadata failed: %w", err)
			}
			// Every PR already landed. Reporting the run as failed would exit
			// non-zero on work that fully succeeded, so surface the Stacks API
			// problem as a warning instead.
			handler.OnEvent(GitHubStackSkippedEvent{Reason: err.Error()})
		}
	}

	return nil
}

// submitBranch creates or updates one PR using its batched push outcome.
func submitBranch(ctx context.Context, deps Deps, info *Info, opts Options, handler Handler, pushResults map[string]error) (string, error) {
	handler.OnEvent(BranchProgressEvent{
		BranchName: info.BranchName,
		Status:     StatusSubmitting,
	})

	if err := pushResults[info.BranchName]; err != nil {
		if errors.Is(err, git.ErrStaleRemoteInfo) {
			err = fmt.Errorf("force-with-lease push of %s failed due to external changes to the remote branch. If you are collaborating on this stack, try 'stackit sync' to pull in changes. Alternatively, use the --force option to bypass the stale info warning", info.BranchName)
		}

		return "", err
	}

	var prURL string
	var err error
	if info.Action == engine.SubmitActionCreate {
		prURL, err = createPullRequestQuiet(ctx, deps, info, handler)
	} else {
		prURL, err = updatePullRequestQuiet(ctx, deps, *info, opts, handler)
	}

	if err != nil {
		return "", err
	}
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

	return prURL, nil
}

// infoNames returns the branch names of a submission plan, in plan order.
func infoNames(infos []Info) []string {
	names := make([]string, len(infos))
	for i, info := range infos {
		names[i] = info.BranchName
	}
	return names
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
func createPullRequestQuiet(ctx context.Context, deps Deps, submissionInfo *Info, handler Handler) (string, error) {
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
	submissionInfo.PRNumber = &prNumber
	prURL := prResult.HTMLURL
	branch := eng.GetBranch(submissionInfo.BranchName)
	// Use bodyToCreate (the body that was actually sent) instead of submissionInfo.Metadata.Body
	// This ensures local state matches what's on GitHub
	if err := eng.UpsertPrInfo(ctx, branch, &engine.PrInfo{
		Number:     &prNumber,
		Title:      submissionInfo.Metadata.Title,
		Body:       bodyToCreate,
		State:      git.PRStateOpen,
		Base:       submissionInfo.Base,
		URL:        prURL,
		IsDraft:    submissionInfo.Metadata.IsDraft,
		LockReason: branch.LockReason(),
		BaseSHA:    submissionInfo.BaseSHA,
	}); err != nil {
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
	baseChanged := prInfo != nil && prInfo.Base != submissionInfo.Base

	// Detect stale base.sha: base branch name is the same but the parent was rewritten
	// (rebased/force-pushed) since the last submit. GitHub retains the old parent tip SHA
	// in base.sha, causing the child PR to show the parent's tip commit in its diff. A
	// fast-forward of the parent does NOT make base.sha stale, so only treat it as stale
	// when the stored BaseSHA is no longer an ancestor of the current parent tip. Fix by
	// temporarily changing the PR base to trunk before setting it back to the actual
	// parent — this forces GitHub to recompute base.sha to the current parent tip.
	parentRewritten := false
	if !baseChanged && prInfo != nil && prInfo.BaseSHA != "" && prInfo.BaseSHA != submissionInfo.BaseSHA {
		isAncestor, err := eng.IsAncestor(ctx, prInfo.BaseSHA, submissionInfo.BaseSHA)
		parentRewritten = err == nil && !isAncestor
	}
	baseSHAStale := baseSHAIsStale(prInfo, submissionInfo, eng.Trunk().Name(), parentRewritten)

	updateOpts := github.UpdatePROptions{
		Title:           &submissionInfo.Metadata.Title,
		Reviewers:       submissionInfo.Metadata.Reviewers,
		TeamReviewers:   submissionInfo.Metadata.TeamReviewers,
		Labels:          submissionInfo.Metadata.Labels,
		Assignees:       submissionInfo.Metadata.Assignees,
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
			baseToStore = prInfo.Base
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
			// A canceled submit needs this too, but must not hang on a slow connection.
			rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), baseRestoreTimeout)
			defer cancel()
			rollbackOpts := github.UpdatePROptions{Base: &submissionInfo.Base}
			if _, rollbackErr := deps.GitHub().UpdatePullRequest(rollbackCtx, *submissionInfo.PRNumber, rollbackOpts); rollbackErr != nil {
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
		baseSHAToStore = prInfo.BaseSHA
	}

	// Get PR URL
	prInfo, _ = branch.PrInfo()
	var prURL string
	if prInfo != nil && prInfo.URL != "" {
		prURL = prInfo.URL
	} else {
		// Get from GitHub
		prResult, err := deps.GitHub().GetPullRequestByBranch(ctx, submissionInfo.BranchName)
		if err == nil && prResult != nil {
			prURL = prResult.HTMLURL
		}
	}

	if err := eng.UpsertPrInfo(ctx, branch, &engine.PrInfo{
		Number:     submissionInfo.PRNumber,
		Title:      submissionInfo.Metadata.Title,
		Body:       submissionInfo.Metadata.Body,
		State:      git.PRStateOpen,
		Base:       baseToStore,
		URL:        prURL,
		IsDraft:    submissionInfo.Metadata.IsDraft,
		LockReason: branch.LockReason(),
		BaseSHA:    baseSHAToStore,
	}); err != nil {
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
	if prInfo == nil || prInfo.BaseSHA == "" {
		return false
	}
	// A base branch name change is handled by the regular base update, which already
	// makes GitHub recompute base.sha.
	if prInfo.Base != info.Base {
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
	return prInfo.BaseSHA != info.BaseSHA && parentRewritten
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
	stackIDs := eng.GetStackIDsForBranches(ctx, branches)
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
	var navigation *pr.Navigation
	for _, info := range infos {
		if info.Action != engine.SubmitActionUpdate || info.Metadata == nil {
			continue
		}
		if navOpts.Location != config.NavigationLocationBody {
			info.Metadata.Body = pr.ComposeBodyWithoutFooter(info.Metadata.Body, info.BranchName, deps.Engine)
			continue
		}
		if navigation == nil {
			navigation = pr.NewNavigation(ctx, deps.Engine, infoNames(infos))
		}
		info.Metadata.Body = navigation.ComposeBody(info.Metadata.Body, info.BranchName, navOpts)
	}
}
