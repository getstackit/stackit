package engine

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/getstackit/stackit/internal/git"
)

// ValidationErrorType distinguishes between conflict errors and system errors
type ValidationErrorType int

const (
	// ValidationErrorNone indicates no error occurred
	ValidationErrorNone ValidationErrorType = iota
	// ValidationErrorConflict indicates a merge conflict occurred
	ValidationErrorConflict
	// ValidationErrorSystem indicates a system error (not a conflict)
	ValidationErrorSystem
)

// getMaxConcurrency returns the maximum number of concurrent validations.
// Uses the configured maxConcurrency if set, otherwise defaults to min(NumCPU, 8).
func (e *engineImpl) getMaxConcurrency() int {
	if e.maxConcurrency > 0 {
		return e.maxConcurrency
	}
	// Default to number of CPUs, capped at 8 to avoid creating too many worktrees
	cpus := runtime.NumCPU()
	if cpus > 8 {
		return 8
	}
	if cpus < 1 {
		return 1
	}
	return cpus
}

// RebaseSpec describes a planned rebase operation
type RebaseSpec struct {
	Branch      string // Branch to rebase
	NewParent   string // New upstream to rebase onto
	OldUpstream string // Current base to replay commits from
}

func (s RebaseSpec) commitRange() git.RevRange {
	return git.RevRange{Base: s.OldUpstream, Head: s.Branch}
}

// RebaseProgress reports live validation activity. Finished means the check
// ended; success or conflict remains part of RebaseValidation.
type RebaseProgress struct {
	Branch string
	// Parent is the rebase target as the spec names it: a branch name or a
	// revision. Callers that display it map revisions back to branch names.
	Parent   string
	Finished bool
}

// RebaseProgressFunc receives live validation activity. It is a display hook:
//
//   - It may be called concurrently from several goroutines (one per sibling
//     branch being validated), so implementations must be safe for concurrent use.
//   - It must return quickly and must not block. Finished is reported after the
//     branch's worktree slot is released, but validation of the level still
//     waits for every callback to return.
//   - A panic inside it is recovered and ignored; it never changes a
//     validation result.
//
// Every Started event is followed by exactly one Finished event for the same
// branch, whatever the outcome (success, conflict, system error, panic).
// Branches skipped before validation starts — blocked by a failed ancestor, or
// canceled while queued — produce no events at all.
type RebaseProgressFunc func(RebaseProgress)

// ValidateRebasesOpts tunes ValidateRebases. The zero value validates without
// reporting progress.
type ValidateRebasesOpts struct {
	// Progress, when non-nil, receives Started/Finished events per branch.
	Progress RebaseProgressFunc
}

// safeReport delivers a progress event, isolating validation from the hook:
// a nil hook is a no-op and a panicking one is swallowed.
func safeReport(report RebaseProgressFunc, event RebaseProgress) {
	if report == nil {
		return
	}
	// A display hook must never affect validation; drop its panic.
	defer func() { _ = recover() }()
	report(event)
}

// FailedRebase describes a single spec that failed validation.
type FailedRebase struct {
	Branch           string              // Branch whose rebase failed
	ErrorType        ValidationErrorType // Conflict vs system error
	ErrorMessage     string              // Error message describing the failure
	ConflictingFiles []string            // Files that have conflicts (if ErrorType is ValidationErrorConflict)
}

// RebaseValidation is the result of dry-run validation
type RebaseValidation struct {
	Success          bool                // Whether all rebases would succeed
	FailedBranch     string              // First branch that failed (kept for single-chain callers; see Failed for all)
	ErrorType        ValidationErrorType // Type of error (conflict vs system error)
	ErrorMessage     string              // Error message describing the failure
	ConflictingFiles []string            // Files that have conflicts (if ErrorType is ValidationErrorConflict)
	Failed           []FailedRebase      // Every spec that failed validation, across all levels
	Blocked          []string            // Specs never attempted because a tracked ancestor's spec failed
	NewSHAs          RevisionMap         // Branch -> resulting SHA after rebase (if successful)
	RerereResolved   map[string]int      // Branch -> number of conflicts auto-resolved by rerere during validation
}

// dryRunRebase performs a rebase without updating branch refs.
// This allows testing if a rebase would succeed without modifying the repository.
// Returns the rebase result, the new SHA (if successful), conflicting files (if any), and any error.
func dryRunRebase(ctx context.Context, g git.Runner, branchName, upstream, oldUpstream string) (git.RebaseOutcome, string, []string, error) {
	outcome := git.RebaseOutcome{Result: git.RebaseDone}

	// Perform rebase in detached HEAD mode using branchName~0.
	// The ~0 suffix resolves to the same commit as branchName but tells git to check out
	// the commit directly (detached HEAD) rather than the branch ref. This means the rebase
	// results stay on the detached HEAD and the actual branch ref remains unchanged,
	// keeping the main repository unmodified during validation.
	_, err := g.Run(ctx, "rebase", "--onto", upstream, oldUpstream, branchName+"~0")
	if err != nil {
		if g.IsRebaseInProgress(ctx) {
			autoOutcome, conflictFiles, autoErr := git.AutoContinueRerereRebase(ctx, g, err)
			if autoErr != nil || autoOutcome.Result == git.RebaseConflict {
				return autoOutcome, "", conflictFiles, autoErr
			}
			outcome = autoOutcome
		} else {
			// Abort rebase if it failed for other reasons
			_, _ = g.Run(ctx, "rebase", "--abort")
			return git.RebaseOutcome{Result: git.RebaseConflict}, "", nil, err
		}
	}

	newSHA, err := g.ReadRevisions(ctx, "HEAD").One()
	if err != nil {
		return git.RebaseOutcome{Result: git.RebaseConflict, RerereResolvedCount: outcome.RerereResolvedCount}, "", nil, fmt.Errorf("failed to get revision after rebase: %w", err)
	}

	// DO NOT update the branch ref - this is the key difference from normal Rebase
	// The branch ref stays unchanged, keeping the main repo unmodified

	return outcome, newSHA, nil, nil
}

// validationLevel represents a group of specs that can be validated in parallel
type validationLevel struct {
	depth int
	specs []RebaseSpec
}

// groupSpecsByDepth organizes specs into levels based on their dependency depth.
// Specs at the same depth can be validated in parallel since they're independent.
func groupSpecsByDepth(graph *StackGraph, specs []RebaseSpec) []validationLevel {
	if len(specs) == 0 {
		return nil
	}

	// Group specs by their depth in the stack
	specsByDepth := make(map[int][]RebaseSpec)
	for _, spec := range specs {
		node := graph.GetNode(spec.Branch)
		if node == nil {
			// Branch not in graph, treat as depth 0
			specsByDepth[0] = append(specsByDepth[0], spec)
			continue
		}
		specsByDepth[node.Depth] = append(specsByDepth[node.Depth], spec)
	}

	// Convert to levels ordered by depth
	levels := make([]validationLevel, 0, len(specsByDepth))
	for _, depth := range slices.Sorted(maps.Keys(specsByDepth)) {
		levels = append(levels, validationLevel{
			depth: depth,
			specs: specsByDepth[depth],
		})
	}

	return levels
}

// validationResult holds the result of validating a single spec
type validationResult struct {
	spec           RebaseSpec
	success        bool
	newSHA         string
	errorMessage   string
	errorType      ValidationErrorType
	oldSHA         string
	conflictFiles  []string
	rerereResolved int
}

// validationState is local to one validation. Original commit ranges are
// independent of replay order. Only the new parent tips depend on earlier levels.
type validationState struct {
	inputs        map[string]replayInput
	rebasedByName sync.Map    // branch name -> new SHA
	rebasedBySHA  sync.Map    // old SHA -> new SHA
	originalTips  RevisionMap // written by the result collector only
}

// ValidateRebases tests if a sequence of rebases will succeed by performing them
// in isolated temporary worktrees. This allows checking for conflicts before
// modifying any state in the main repository.
//
// IMPORTANT: This uses dry-run rebases that do NOT update branch refs, keeping
// the main repository completely unmodified.
//
// Returns a RebaseValidation carrying every failure (Failed), the specs never
// attempted because an ancestor failed (Blocked), and the new SHAs of every
// spec that validated cleanly — a failure in one stack does not stop
// validation of branches in unrelated stacks. Worktrees are cleaned up
// automatically regardless of outcome.
//
// Uses parallel validation for improved performance on wide stacks. Branches at
// the same depth are validated concurrently, providing 2-3x speedup for stacks
// with many sibling branches.
//
// The function respects a maximum concurrency limit to avoid creating too many worktrees.
// Results are tracked thread-safely across parallel validations.
func (e *engineImpl) ValidateRebases(ctx context.Context, specs []RebaseSpec, opts ValidateRebasesOpts) (*RebaseValidation, error) {
	if len(specs) == 0 {
		return &RebaseValidation{Success: true, NewSHAs: RevisionMap{}, RerereResolved: map[string]int{}}, nil
	}

	// Prune stale worktree entries ONCE before starting parallel validation.
	// This cleans up entries in .git/worktrees/ that may be left behind from
	// incomplete cleanup after failed, canceled, or crashed operations.
	// We do this before any parallel worktree creation to avoid race conditions
	// where a prune call could interfere with a worktree being created by another goroutine.
	_ = e.git.PruneWorktrees(ctx)

	// Validate specs for duplicate branches (programming error, but check anyway)
	seenBranches := make(map[string]bool)
	for _, spec := range specs {
		if seenBranches[spec.Branch] {
			return nil, fmt.Errorf("duplicate branch in specs: %s", spec.Branch)
		}
		seenBranches[spec.Branch] = true
	}

	// Group specs by dependency depth
	graph := e.Graph(ctx, SortStrategySmart)
	levels := groupSpecsByDepth(graph, specs)

	result := &RebaseValidation{
		Success:        true,
		NewSHAs:        make(RevisionMap),
		RerereResolved: make(map[string]int),
	}

	state := &validationState{
		inputs:       e.readReplayInputs(ctx, specs),
		originalTips: make(RevisionMap),
	}

	// Maximum number of concurrent worktrees
	maxConcurrency := e.getMaxConcurrency()

	// Slow-path validations reuse worktrees from a shared pool instead of
	// paying a full-checkout `git worktree add` + remove per spec. The pool is
	// lazy: a validation run fully served by the conflict-free fast path
	// creates no worktrees at all. Concurrent acquires are bounded by the
	// per-level semaphore, so the pool never grows past maxConcurrency.
	pool := &validationWorktreePool{
		cleanups: map[WorktreePath]func(){},
		create: func() (WorktreePath, func(), error) {
			return e.CreateTemporaryWorktreeWithOptions(ctx, "HEAD", "stackit-validate-*", WorktreeCheckoutFull, WorktreePruneSkip)
		},
	}
	defer pool.drain()

	// Process each level sequentially (levels must wait for prior levels).
	// A failure prunes only that branch's descendants: their specs are recorded
	// as Blocked and skipped, while specs in unrelated stacks keep validating.
	// This keeps one conflicted stack from silently canceling validation of
	// every other stack's deeper branches.
	failedOrBlocked := make(map[string]bool)
	for _, level := range levels {
		runnable := level.specs[:0:0]
		for _, spec := range level.specs {
			if specAncestorFailed(graph, spec.Branch, failedOrBlocked) {
				failedOrBlocked[spec.Branch] = true
				result.Blocked = append(result.Blocked, spec.Branch)
				continue
			}
			runnable = append(runnable, spec)
		}
		if len(runnable) == 0 {
			continue
		}
		failures := e.processValidationLevel(ctx, validationLevel{depth: level.depth, specs: runnable}, maxConcurrency, pool, result, state, opts.Progress)
		for _, f := range failures {
			failedOrBlocked[f.Branch] = true
		}
	}

	// A branch can advance while earlier levels are replaying. Verify the
	// input tips together before handing any results to callers. Application
	// still takes its own snapshot and uses compare-and-swap ref updates.
	if len(state.originalTips) > 0 {
		current := e.git.ReadRevisions(ctx, slices.Collect(maps.Keys(state.originalTips))...)
		for branch, tip := range state.originalTips {
			rev, err := current.Get(branch)
			if err != nil {
				return nil, fmt.Errorf("failed to verify %s after rebase validation: %w", branch, err)
			}
			if rev != tip {
				return nil, fmt.Errorf("branch %s changed during rebase validation", branch)
			}
		}
	}
	return result, nil
}

// validationWorktreePool hands out reusable temporary worktrees for slow-path
// rebase validation. Worktrees are created lazily on first acquire and kept
// for reuse across specs and levels; drain removes everything at the end of
// the validation run. Callers are bounded by the level semaphore, so at most
// maxConcurrency worktrees ever exist.
type validationWorktreePool struct {
	mu       sync.Mutex
	idle     []WorktreePath
	cleanups map[WorktreePath]func()
	create   func() (WorktreePath, func(), error)
}

// acquire returns an idle worktree or creates a new one.
func (p *validationWorktreePool) acquire() (WorktreePath, error) {
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		path := p.idle[n-1]
		p.idle = p.idle[:n-1]
		p.mu.Unlock()
		return path, nil
	}
	p.mu.Unlock()

	// Create outside the lock — `git worktree add` is the expensive part and
	// concurrent acquires must not serialize on it.
	path, cleanup, err := p.create()
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.cleanups[path] = cleanup
	p.mu.Unlock()
	return path, nil
}

// release returns a clean worktree to the pool for reuse. Only worktrees with
// no rebase in progress may be released; callers abort first.
func (p *validationWorktreePool) release(path WorktreePath) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.idle = append(p.idle, path)
}

// destroy removes a worktree whose state is no longer trustworthy (e.g. a
// panic mid-rebase) instead of returning it to the pool.
func (p *validationWorktreePool) destroy(path WorktreePath) {
	p.mu.Lock()
	cleanup := p.cleanups[path]
	delete(p.cleanups, path)
	p.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
}

// drain removes every worktree the pool ever created.
func (p *validationWorktreePool) drain() {
	p.mu.Lock()
	cleanups := slices.Collect(maps.Values(p.cleanups))
	p.cleanups = map[WorktreePath]func(){}
	p.idle = nil
	p.mu.Unlock()
	for _, cleanup := range cleanups {
		cleanup()
	}
}

// specAncestorFailed reports whether any tracked ancestor of branchName is in
// the failed-or-blocked set. Levels are processed in ascending depth order, so
// every ancestor's outcome is already decided when its descendants are checked.
func specAncestorFailed(graph *StackGraph, branchName string, failedOrBlocked map[string]bool) bool {
	node := graph.GetNode(branchName)
	if node == nil {
		return false
	}
	for parent := node.Parent; parent != ""; {
		if failedOrBlocked[parent] {
			return true
		}
		parentNode := graph.GetNode(parent)
		if parentNode == nil {
			return false
		}
		parent = parentNode.Parent
	}
	return false
}

// runValidationSlot acquires a concurrency slot, reports Started, and runs
// validate, converting a panic into a system-error result. The slot is released
// before returning so the caller can report Finished without holding it.
// started reports whether a Started event was emitted (false when the context
// was canceled while queued), so the caller keeps Started/Finished balanced.
func runValidationSlot(
	ctx context.Context,
	spec RebaseSpec,
	semaphore chan struct{},
	progress RebaseProgressFunc,
	validate func() validationResult,
) (res validationResult, started bool) {
	// Check parent context before acquiring semaphore so an outer cancel
	// (e.g. user Ctrl+C) short-circuits queued siblings.
	select {
	case <-ctx.Done():
		return validationResult{
			spec:         spec,
			success:      false,
			errorMessage: "validation canceled",
			errorType:    ValidationErrorSystem,
		}, false
	case semaphore <- struct{}{}:
	}
	defer func() { <-semaphore }()
	defer func() {
		if r := recover(); r != nil {
			res = validationResult{
				spec:         spec,
				success:      false,
				errorMessage: fmt.Sprintf("panic during validation: %v", r),
				errorType:    ValidationErrorSystem,
			}
		}
	}()

	started = true
	safeReport(progress, RebaseProgress{Branch: spec.Branch, Parent: spec.NewParent})
	return validate(), started
}

// processValidationLevel processes all specs at a given depth level in parallel.
// Returns every failed spec at this level (empty if all succeeded).
//
// Siblings at the same depth are independent: one failing does not invalidate
// the others. We let every sibling run to completion so that a failed sibling
// does not cancel an in-flight successful one — that race would silently drop
// the survivor from NewSHAs and prevent it from being restacked. Every failure
// is recorded (not just the first): the caller uses the full set to prune each
// failed branch's descendants while other stacks keep validating.
func (e *engineImpl) processValidationLevel(
	ctx context.Context,
	level validationLevel,
	maxConcurrency int,
	pool *validationWorktreePool,
	result *RebaseValidation,
	state *validationState,
	progress RebaseProgressFunc,
) []FailedRebase {
	// Within each level, validate specs in parallel
	semaphore := make(chan struct{}, maxConcurrency)
	results := make(chan validationResult, len(level.specs))
	var wg sync.WaitGroup

	for _, spec := range level.specs {
		wg.Go(func() {
			valResult, started := runValidationSlot(ctx, spec, semaphore, progress, func() validationResult {
				return e.validateSingleSpec(ctx, spec, pool, state)
			})
			if started {
				// Reported after the worktree slot is released so a slow
				// consumer does not hold back queued siblings, but before the
				// result is sent: ValidateRebases returns once every result
				// arrives, so no progress event can outlive the call.
				safeReport(progress, RebaseProgress{Branch: spec.Branch, Parent: spec.NewParent, Finished: true})
			}
			// Exactly one result per spec, sent outside any recover so a
			// misbehaving progress hook cannot produce a second one.
			results <- valResult
		})
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	// Collect every sibling's result, accumulating all failures and successes.
	var failures []FailedRebase
	for valResult := range results {
		if !valResult.success {
			failures = append(failures, FailedRebase{
				Branch:           valResult.spec.Branch,
				ErrorType:        valResult.errorType,
				ErrorMessage:     valResult.errorMessage,
				ConflictingFiles: valResult.conflictFiles,
			})
			continue
		}

		// Store successful result
		result.NewSHAs[valResult.spec.Branch] = valResult.newSHA
		if valResult.rerereResolved > 0 {
			result.RerereResolved[valResult.spec.Branch] = valResult.rerereResolved
		}
		state.rebasedByName.Store(valResult.spec.Branch, valResult.newSHA)
		if valResult.oldSHA != "" {
			state.rebasedBySHA.Store(valResult.oldSHA, valResult.newSHA)
			state.originalTips[valResult.spec.Branch] = valResult.oldSHA
		}
	}

	if len(failures) > 0 {
		result.Success = false
		result.Failed = append(result.Failed, failures...)
		// Keep the legacy first-failure fields for single-chain callers
		// (move, pluck, flatten) that report exactly one conflict.
		if result.FailedBranch == "" {
			first := failures[0]
			result.FailedBranch = first.Branch
			result.ErrorMessage = first.ErrorMessage
			result.ErrorType = first.ErrorType
			result.ConflictingFiles = first.ConflictingFiles
		}
	}

	return failures
}

// validateSingleSpec validates a single rebase spec in isolation.
func (e *engineImpl) validateSingleSpec(
	ctx context.Context,
	spec RebaseSpec,
	pool *validationWorktreePool,
	state *validationState,
) validationResult {
	// Resolve NewParent to handle rebased parents: try branch name first, then SHA lookup.
	resolvedParent := spec.NewParent
	if val, ok := state.rebasedByName.Load(spec.NewParent); ok {
		if str, ok := val.(string); ok {
			resolvedParent = str
		}
	} else if val, ok := state.rebasedBySHA.Load(spec.NewParent); ok {
		if str, ok := val.(string); ok {
			resolvedParent = str
		}
	}

	// Fast path: skip worktree creation for linear branches where the
	// parent and branch changes touch disjoint file sets (conflict impossible).
	input := state.inputs[spec.Branch]
	if newSHA, ok := e.tryConflictFreeReplay(ctx, spec, resolvedParent, input); ok {
		return validationResult{
			spec:    spec,
			success: true,
			newSHA:  newSHA,
			oldSHA:  input.commits[0].SHA,
		}
	}

	// Slow path: dry-run the rebase inside a pooled temporary worktree.
	// Acquire reuses a worktree from an earlier spec when one is idle; the
	// rebase below checks out its own target commit, so no per-spec reset is
	// needed between uses.
	worktreePath, err := pool.acquire()
	if err != nil {
		return validationResult{
			spec:         spec,
			success:      false,
			errorMessage: fmt.Sprintf("failed to create worktree: %v", err),
			errorType:    ValidationErrorSystem,
		}
	}
	// Reusable stays false only when we exit abnormally (a panic unwinding
	// through this frame): the worktree may be mid-rebase, so it is removed
	// rather than handed to the next spec. Both normal exits below abort any
	// in-progress rebase first, leaving the worktree clean for reuse.
	reusable := false
	defer func() {
		if reusable {
			pool.release(worktreePath)
		} else {
			pool.destroy(worktreePath)
		}
	}()

	wtGit := git.NewRunnerWithPath(worktreePath.String(), nil)

	// Get the branch's current SHA before rebasing (to track old SHA -> new SHA mapping).
	oldBranchSHA, err := wtGit.ReadRevisions(ctx, spec.Branch).One()
	if err != nil {
		// Branch may not exist — not fatal, just means we can't track the SHA mapping.
		oldBranchSHA = ""
	}

	// Perform dry-run rebase
	rebaseResult, newSHA, conflictFiles, err := dryRunRebase(ctx, wtGit, spec.Branch, resolvedParent, spec.OldUpstream)
	if err != nil || rebaseResult.Result == git.RebaseConflict {
		errorMsg := fmt.Sprintf("conflict rebasing %s onto %s", spec.Branch, spec.NewParent)
		errorType := ValidationErrorConflict
		if err != nil {
			errorMsg = fmt.Sprintf("rebase failed for %s: %v", spec.Branch, err)
			errorType = ValidationErrorSystem
		}

		if wtGit.IsRebaseInProgress(ctx) {
			_ = wtGit.RebaseAbort(ctx)
		}

		reusable = true
		return validationResult{
			spec:          spec,
			success:       false,
			errorMessage:  errorMsg,
			errorType:     errorType,
			conflictFiles: conflictFiles,
		}
	}

	reusable = true
	return validationResult{
		spec:           spec,
		success:        true,
		newSHA:         newSHA,
		oldSHA:         oldBranchSHA,
		rerereResolved: rebaseResult.RerereResolvedCount,
	}
}

type replayInput struct {
	commits []git.CommitMetadata
	files   []string
}

// readReplayInputs batches only the original side of each replay. Pin the
// diff to the same commit we will replay. Missing or failed reads leave that
// branch on the worktree path, as do empty and non-linear histories.
func (e *engineImpl) readReplayInputs(ctx context.Context, specs []RebaseSpec) map[string]replayInput {
	ranges := make([]git.RevRange, 0, len(specs))
	for _, spec := range specs {
		ranges = append(ranges, spec.commitRange())
	}
	histories := e.git.ReadCommitRanges(ctx, ranges...)
	inputs := make(map[string]replayInput, len(specs))
	diffs := make([]git.RevRange, 0, len(specs))
	for _, spec := range specs {
		commits, err := histories.Get(spec.commitRange().String())
		if err != nil || len(commits) == 0 || !commitRangeIsLinear(commits, spec.OldUpstream) {
			continue
		}
		inputs[spec.Branch] = replayInput{commits: commits}
		diffs = append(diffs, git.RevRange{Base: spec.OldUpstream, Head: commits[0].SHA})
	}
	files := e.git.ReadDiffs(ctx, git.DiffNames, diffs...)
	for _, spec := range specs {
		input, ok := inputs[spec.Branch]
		if !ok {
			continue
		}
		rr := git.RevRange{Base: spec.OldUpstream, Head: input.commits[0].SHA}
		diff, err := files.Get(rr.String())
		if err != nil {
			delete(inputs, spec.Branch)
			continue
		}
		input.files = diff.Files
		inputs[spec.Branch] = input
	}
	return inputs
}

// tryConflictFreeReplay tries to produce the rebased SHA without a worktree for
// branches where the parent's new changes and the branch's changes touch
// completely disjoint file sets (a content conflict is therefore impossible).
//
// Multi-commit branches are supported only when the commit range is linear: each
// commit is replayed individually, oldest first, chained onto the previous
// rebased result so per-commit author identity and messages are preserved. The
// branch-level disjoint-file check is a sufficient conflict guarantee for every
// commit, because each commit's changes are a subset of the branch's overall
// changes — none of which touch a file the parent changed.
//
// Returns (newSHA, true) on success, where newSHA is the rebased branch tip;
// returns ("", false) to signal the caller to fall back to the full worktree path.
func (e *engineImpl) tryConflictFreeReplay(
	ctx context.Context,
	spec RebaseSpec,
	resolvedParent string,
	input replayInput,
) (string, bool) {
	commits := input.commits
	if len(commits) == 0 {
		return "", false
	}

	// Only now is the parent's actual rebased tree available. A single
	// comparison lets Git resolve both trees directly in one process.
	parentRange := git.RevRange{Base: spec.OldUpstream, Head: resolvedParent}
	parentDiff, err := e.git.ReadDiffs(ctx, git.DiffNames, parentRange).One()
	if err != nil || rebaseFileOverlap(parentDiff.Files, input.files) {
		return "", false
	}

	// File sets are disjoint — replay each commit onto the new base. commits is
	// newest-first, so iterate in reverse (oldest first). The oldest commit's
	// original parent is OldUpstream; every later commit's original parent is the
	// commit immediately before it. Each replayed commit becomes the new base for
	// the next, so author identity and message are preserved per commit.
	newBase := resolvedParent
	for i, commit := range slices.Backward(commits) {
		mergeBase := spec.OldUpstream
		if i+1 < len(commits) {
			mergeBase = commits[i+1].SHA
		}
		newSHA, ok := e.replayCommitConflictFree(ctx, commit, mergeBase, newBase)
		if !ok {
			return "", false
		}
		newBase = newSHA
	}
	return newBase, true
}

// commitRangeIsLinear reports whether commits (newest-first) form a simple
// single-parent chain rooted at oldUpstream. The replay fast path relies on that
// shape to preserve git rebase semantics; merge commits and side-branch commits
// must fall back to the real worktree rebase.
func commitRangeIsLinear(commits []git.CommitMetadata, oldUpstream string) bool {
	for i, commit := range slices.Backward(commits) {
		parents := commit.Parents
		if len(parents) != 1 {
			return false
		}

		expectedParent := oldUpstream
		if i+1 < len(commits) {
			expectedParent = commits[i+1].SHA
		}
		if parents[0] != expectedParent {
			return false
		}
	}
	return true
}

// replayCommitConflictFree replays a single commit onto newBase without a
// worktree, given the commit's original parent (the 3-way merge base). The caller
// must have established that the branch's changes are disjoint from the new base's
// changes, so the merge is guaranteed conflict-free.
//
// Returns (newSHA, true) on success; returns ("", false) to signal fallback.
func (e *engineImpl) replayCommitConflictFree(
	ctx context.Context,
	commit git.CommitMetadata, mergeBase, newBase string,
) (string, bool) {
	// Compute the rebased tree via merge-tree.
	// git merge-tree --write-tree --merge-base <base> <ours> <theirs>
	// OURS  = newBase  (the rebased parent so far)
	// THEIRS = commitSHA (this commit's snapshot on top of its original parent)
	treeSHARaw, err := e.git.Run(ctx,
		"merge-tree", "--write-tree", "--merge-base", mergeBase, newBase, commit.SHA)
	if err != nil {
		return "", false
	}
	// merge-tree --write-tree may emit additional lines (conflict markers) after
	// the tree SHA on a conflict; a non-zero exit covers that, but trim just in case.
	firstLine, _, _ := strings.Cut(treeSHARaw, "\n")
	treeSHA := strings.TrimSpace(firstLine)
	if treeSHA == "" {
		return "", false
	}

	// Preserve the original commit's author identity and message.
	env := []string{
		"GIT_AUTHOR_NAME=" + strings.TrimSpace(commit.AuthorName),
		"GIT_AUTHOR_EMAIL=" + strings.TrimSpace(commit.AuthorEmail),
		"GIT_AUTHOR_DATE=" + strings.TrimSpace(commit.AuthorDate),
	}

	newSHARaw, err := e.git.RunWithEnv(ctx, env,
		"commit-tree", treeSHA, "-p", newBase, "-m", strings.TrimSpace(commit.Message))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(newSHARaw), true
}

// rebaseFileOverlap reports whether two sorted file-path slices share any element.
// Both slices must be sorted (GetChangedFiles guarantees this).
func rebaseFileOverlap(a, b []string) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			return true
		}
	}
	return false
}
