package submit

import (
	"time"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// Event represents a feedback event from the submit action.
// Implementations should use type switches to handle specific event types.
type Event interface {
	submitEvent() // marker method for type safety
}

// StackSnapshot contains the branch relationships and metadata needed to render
// the stack being submitted. This is action-layer data; adapters decide how to
// visualize it.
type StackSnapshot struct {
	Branches      []string                       // branches in the stack, in order
	CurrentBranch string                         // currently checked out branch
	TrunkBranch   string                         // trunk/main branch name
	ParentMap     map[string]string              // branch -> parent
	FixedMap      map[string]bool                // branch -> is fixed (doesn't need restack)
	ScopeMap      map[string]string              // branch -> scope
	WorktreeMap   map[string]engine.WorktreePath // branch -> worktree path (for stack roots with managed worktrees)
}

// StackDisplayEvent indicates the initial stack visualization phase.
// Handlers can use this to display the branches that will be processed.
type StackDisplayEvent struct {
	Stack StackSnapshot
}

func (StackDisplayEvent) submitEvent() {}

// RestackEvent indicates restack phase status. Summary is set on completion.
type RestackEvent struct {
	Started   bool
	Completed bool
	Summary   actions.RestackSummary
}

func (RestackEvent) submitEvent() {}

// RestackBranchEvent reports the outcome of restacking one branch before
// submit. It carries the same event every restacking command reports.
type RestackBranchEvent struct {
	actions.RestackBranchEvent
}

func (RestackBranchEvent) submitEvent() {}

// PreparingEvent brackets the preparation phase: validation plus the remote
// branch and PR status reads. Completed is emitted once that remote work is
// done and before planning can prompt for PR metadata. A run that fails during
// preparation returns without the Completed event.
type PreparingEvent struct {
	Completed bool
}

func (PreparingEvent) submitEvent() {}

// PRContentPreview is the replacement text proposed by submit --regenerate.
// Generated stack sections are added by the normal footer synchronization.
type PRContentPreview struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// BranchPlanEvent indicates what will happen to each branch.
type BranchPlanEvent struct {
	Base         string            // resolved submit target, excluding worktree anchors
	PreviousBase string            // last known base of an existing PR
	Draft        bool              // creating as a draft
	Regenerated  *PRContentPreview // present for regeneration dry runs
	BranchName   string
	Action       engine.SubmitAction
	PRNumber     *git.PRNumber // existing PR number for updates, nil for creates
	IsCurrent    bool
	Empty        bool // branch has no commits relative to its parent
	Skipped      bool
	SkipReason   string
}

func (BranchPlanEvent) submitEvent() {}

// PlanningCompleteEvent indicates that all BranchPlanEvents have been emitted.
// Handlers that buffer plan rows can render the complete plan before any
// confirmation prompt or submission starts.
type PlanningCompleteEvent struct{}

func (PlanningCompleteEvent) submitEvent() {}

// BranchWarningEvent surfaces a non-fatal warning raised while submitting a
// branch (e.g. labels or reviewers could not be applied). Warnings must flow
// through the handler rather than direct console output: the interactive
// runner quiets the console while the TUI is active, so direct writes during
// the submission phase are silently dropped.
type BranchWarningEvent struct {
	BranchName string
	Warning    string
}

func (BranchWarningEvent) submitEvent() {}

// SubmissionStartEvent indicates the submission phase is beginning.
type SubmissionStartEvent struct {
	Branches []BranchInfo
}

func (SubmissionStartEvent) submitEvent() {}

// PushEvent describes the batched branch push before PR creation or updates.
type PushEvent struct {
	BranchCount int
	Completed   bool
}

func (PushEvent) submitEvent() {}

// BranchProgressEvent indicates per-branch submission progress.
type BranchProgressEvent struct {
	BranchName string
	Status     BranchStatus
	URL        string // set on success
	Error      error  // set on failure
}

func (BranchProgressEvent) submitEvent() {}

// GitHubStackSyncedEvent reports that submit reconciled GitHub's native Stack
// metadata after every PR in the selected chain was submitted.
type GitHubStackSyncedEvent struct {
	Number       github.StackNumber
	PullRequests []git.PRNumber
	Action       github.StackSyncAction
}

func (GitHubStackSyncedEvent) submitEvent() {}

// GitHubStackSkippedEvent reports that native GitHub Stack sync was enabled by
// config but did not run, either because the submitted branches are ineligible
// or because the Stacks API call failed. Configured sync is best-effort so the
// submit still succeeds; the explicit --with-native-stack flag fails instead.
type GitHubStackSkippedEvent struct {
	Reason string
}

func (GitHubStackSkippedEvent) submitEvent() {}

// CompletionOutcome classifies how a submit run ended, so handlers can decide
// presentation without string-matching messages.
type CompletionOutcome string

// CompletionOutcome values.
const (
	OutcomeComplete        CompletionOutcome = "complete"          // branches were submitted
	OutcomeUpToDate        CompletionOutcome = "up-to-date"        // nothing needed submitting
	OutcomeDryRun          CompletionOutcome = "dry-run"           // plan reported, nothing submitted
	OutcomeCanceled        CompletionOutcome = "canceled"          // user declined a confirmation
	OutcomeNothingToSubmit CompletionOutcome = "nothing-to-submit" // no branches in scope / untracked
	OutcomeOnTrunk         CompletionOutcome = "on-trunk"          // checked out on trunk; nothing to submit from here
	OutcomeFailed          CompletionOutcome = "failed"            // at least one branch failed
)

// CompletionEvent indicates the action has finished.
type CompletionEvent struct {
	Outcome  CompletionOutcome
	Message  string        // human-readable detail, e.g. "All PRs up to date"
	Duration time.Duration // elapsed run time; set when branches were submitted
}

// Success reports whether the run ended without failure or cancellation.
func (e CompletionEvent) Success() bool {
	return e.Outcome != OutcomeFailed && e.Outcome != OutcomeCanceled
}

func (CompletionEvent) submitEvent() {}

// BranchStatus represents the status of a branch during submission.
type BranchStatus string

// BranchStatus values for tracking submission progress.
const (
	StatusPending    BranchStatus = "pending"
	StatusSubmitting BranchStatus = "submitting"
	StatusSyncing    BranchStatus = "syncing"
	StatusDone       BranchStatus = "done"
	StatusError      BranchStatus = "error"
	StatusSkipped    BranchStatus = "skipped"
)

// BranchInfo contains information about a branch for submission tracking.
type BranchInfo struct {
	Name     string
	Action   engine.SubmitAction
	PRNumber *git.PRNumber
}
