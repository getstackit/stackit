package stack

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	submitAction "github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	submitComponent "github.com/getstackit/stackit/internal/tui/components/submit"
)

// newTestInteractiveSubmitHandler builds an interactive handler over a mock
// runner with the given preparation-notice delay.
func newTestInteractiveSubmitHandler(out output.Output, runner *tui.MockRunner, delay time.Duration) *InteractiveSubmitHandler {
	h := NewInteractiveSubmitHandler(runner, submitComponent.NewModel(nil), out, SubmitCompact)
	h.preparingDelay = delay
	return h
}

func preparationNoticePending(h *InteractiveSubmitHandler) bool {
	h.preparingMu.Lock()
	defer h.preparingMu.Unlock()
	return h.preparingTimer != nil
}

func TestPreparationNoticeLifecycle(t *testing.T) {
	t.Parallel()
	const notice = "Checking remote branches and PR status"

	t.Run("quick preparation stays silent", func(t *testing.T) {
		t.Parallel()
		out := output.NewTestOutput()
		h := newTestInteractiveSubmitHandler(out, tui.NewMockRunner(), time.Hour)
		h.OnEvent(submitAction.PreparingEvent{})
		require.True(t, preparationNoticePending(h))
		h.OnEvent(submitAction.PreparingEvent{Completed: true})
		require.False(t, preparationNoticePending(h))
		require.Empty(t, out.String())
	})

	t.Run("slow preparation explains the wait once", func(t *testing.T) {
		t.Parallel()
		out := output.NewTestOutput()
		h := newTestInteractiveSubmitHandler(out, tui.NewMockRunner(), time.Millisecond)
		h.OnEvent(submitAction.PreparingEvent{})
		require.Eventually(t, func() bool {
			h.preparingMu.Lock()
			defer h.preparingMu.Unlock()
			return strings.Contains(out.String(), notice)
		}, time.Second, time.Millisecond)
		h.OnEvent(submitAction.PreparingEvent{Completed: true})
		require.Equal(t, 1, strings.Count(out.String(), notice))
	})

	t.Run("completion cancels a pending notice", func(t *testing.T) {
		t.Parallel()
		out := output.NewTestOutput()
		h := newTestInteractiveSubmitHandler(out, tui.NewMockRunner(), time.Hour)
		h.OnEvent(submitAction.PreparingEvent{})
		h.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeUpToDate, Message: "All PRs up to date"})
		require.False(t, preparationNoticePending(h))
		require.NotContains(t, out.String(), notice)
	})

	t.Run("confirm stops the notice before prompting", func(t *testing.T) {
		t.Parallel()
		out := output.NewTestOutput()
		h := newTestInteractiveSubmitHandler(out, tui.NewMockRunner(), time.Hour)
		pendingAtPrompt := true
		h.promptConfirm = func(string, bool) (bool, error) {
			pendingAtPrompt = preparationNoticePending(h)
			return true, nil
		}
		h.OnEvent(submitAction.PreparingEvent{})
		confirmed, err := h.Confirm("Submit?", true)
		require.NoError(t, err)
		require.True(t, confirmed)
		require.False(t, pendingAtPrompt)
		require.NotContains(t, out.String(), notice)
	})

	t.Run("stopping is idempotent", func(t *testing.T) {
		t.Parallel()
		out := output.NewTestOutput()
		h := newTestInteractiveSubmitHandler(out, tui.NewMockRunner(), time.Hour)
		h.OnEvent(submitAction.PreparingEvent{})
		h.StopPreparationNotice()
		h.StopPreparationNotice() // idempotent
		require.False(t, preparationNoticePending(h))
	})
}

func TestInteractiveSubmitHandlerPushActivity(t *testing.T) {
	t.Parallel()
	runner := tui.NewMockRunner()
	h := newTestInteractiveSubmitHandler(output.NewTestOutput(), runner, time.Hour)

	h.OnEvent(submitAction.PushEvent{BranchCount: 2})
	h.OnEvent(submitAction.PushEvent{BranchCount: 2, Completed: true})

	require.Equal(t, []tea.Msg{
		submitComponent.ActivityMsg{Message: "Pushing 2 branches..."},
		submitComponent.ActivityMsg{},
	}, runner.Messages())
}

func TestSimpleSubmitHandlerReportsPush(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	h := NewSimpleSubmitHandler(out, SubmitCompact)

	h.OnEvent(submitAction.PushEvent{BranchCount: 1})
	h.OnEvent(submitAction.PushEvent{BranchCount: 1, Completed: true})

	got := out.String()
	require.Equal(t, 1, strings.Count(got, "Pushing 1 branch..."))
	require.Equal(t, got, ansi.Strip(got), "non-TTY output must be plain text")
}

func TestCompactPlanRetainsExceptionalSkips(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	h := NewSimpleSubmitHandler(out, SubmitCompact)
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: "feat/current", Skipped: true, SkipReason: "no existing PR", IsCurrent: true})
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: "feat/parent", Skipped: true, SkipReason: "no changes"})
	h.OnEvent(submitAction.PlanningCompleteEvent{})
	require.Contains(t, out.String(), "feat/current skipped: no existing PR")
	require.NotContains(t, out.String(), "feat/parent")
}

func TestCompactPlanGroupsSkipsByReason(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	h := NewSimpleSubmitHandler(out, SubmitCompact)
	for _, name := range []string{"skip-a", "skip-b", "skip-c", "skip-d", "skip-e"} {
		h.OnEvent(submitAction.BranchPlanEvent{BranchName: name, Skipped: true, SkipReason: "no existing PR"})
	}
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: "locked", Skipped: true, SkipReason: "locked"})
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: "empty", Action: "create", Empty: true})
	h.OnEvent(submitAction.PlanningCompleteEvent{})

	got := out.String()
	require.Equal(t, 1, strings.Count(got, "no existing PR"), "one line per skip reason")
	require.Contains(t, got, "○ skip-a, skip-b, skip-c and 2 more skipped: no existing PR")
	require.NotContains(t, got, "skip-d")
	require.Contains(t, got, "○ locked skipped: locked")
	require.Contains(t, got, "○ empty has no commits")
}

func TestSimpleSubmitHandlerCompactPrintsFullBranchNames(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	h := NewSimpleSubmitHandler(out, SubmitCompact)
	skipped := "alice/20260901000000/fix-tests"
	created := "bob/20260905000000/add-feature"
	updated := "bob/20260905000001/update-docs"

	h.OnEvent(submitAction.BranchPlanEvent{BranchName: skipped, Skipped: true, SkipReason: "no existing PR"})
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: created, Action: "create"})
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: updated, Action: "update", PRNumber: new(git.PRNumber(7))})
	h.OnEvent(submitAction.SubmissionStartEvent{Branches: []submitAction.BranchInfo{
		{Name: created, Action: "create"},
		{Name: updated, Action: "update", PRNumber: new(git.PRNumber(7))},
	}})
	h.OnEvent(submitAction.BranchProgressEvent{BranchName: created, Status: submitAction.StatusDone, URL: "https://github.com/o/r/pull/8"})
	h.OnEvent(submitAction.BranchProgressEvent{BranchName: updated, Status: submitAction.StatusDone, URL: "https://github.com/o/r/pull/7"})
	h.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeComplete})

	got := out.String()
	require.Contains(t, got, "○ "+skipped+" skipped: no existing PR")
	require.Contains(t, got, created+"  #8  https://github.com/o/r/pull/8")
	require.Contains(t, got, updated+"  #7 updated")
}

func TestSimpleSubmitHandlerStreamsOneListWithURLsOnCreates(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)
	updated := "jonnii/20260511011552/guard-runner.repoRoot-reads-with-repoMu-to-fix"
	created := "jonnii/20260511011552/add-feature"

	handler.OnEvent(submitAction.SubmissionStartEvent{
		Branches: []submitAction.BranchInfo{
			{Name: updated, Action: "update"},
			{Name: created, Action: "create"},
		},
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: updated,
		Status:     submitAction.StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/934",
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: created,
		Status:     submitAction.StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/935",
	})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeComplete, Message: "Submit complete"})

	got := out.String()
	require.Contains(t, got, "Submitting 2 branches")
	// Piped output keeps full branch names so they can be passed back to
	// `stackit checkout`.
	require.Contains(t, got, "✓ "+updated+" #934 updated")
	require.Contains(t, got, "✓ "+created+" #935 created")
	// Only the newly created PR prints its raw URL; no trailing summary block
	// repeats the list.
	require.Contains(t, got, "     https://github.com/getstackit/stackit/pull/935")
	require.NotContains(t, got, "https://github.com/getstackit/stackit/pull/934")
	require.NotContains(t, got, "Pull requests")
}

func TestSimpleSubmitHandlerPreservesURLAcrossFooterSync(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)
	branch := "jonnii/20260511011552/guard-runner.repoRoot-reads-with-repoMu-to-fix"

	handler.OnEvent(submitAction.SubmissionStartEvent{
		Branches: []submitAction.BranchInfo{{
			Name:   branch,
			Action: "create",
		}},
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: branch,
		Status:     submitAction.StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/934",
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: branch,
		Status:     submitAction.StatusSyncing,
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: branch,
		Status:     submitAction.StatusDone,
	})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeComplete, Message: "Submit complete"})

	got := out.String()
	require.Equal(t, 1, strings.Count(got, "https://github.com/getstackit/stackit/pull/934"))
	require.NotContains(t, got, "syncing")
	require.Equal(t, 1, strings.Count(got, "✓ "+branch), "footer sync must not re-report a finished branch")
}

func TestSimpleSubmitHandlerMergesPlanIntoStackList(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)
	current := "jonnii/20260511011552/current-branch"
	skipped := "jonnii/20260511011552/skipped-branch"

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:      []string{skipped, current},
		CurrentBranch: current,
		TrunkBranch:   "main",
		ScopeMap:      map[string]string{current: "CORE"},
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: skipped,
		Skipped:    true,
		SkipReason: "no changes",
	})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: current,
		Action:     "create",
		IsCurrent:  true,
	})
	handler.OnEvent(submitAction.PlanningCompleteEvent{})

	got := ansi.Strip(out.String())
	require.Contains(t, got, "Submit plan → main")
	require.Contains(t, got, "Will submit (1)")
	require.Contains(t, got, "● "+current+" [CORE] → main  create")
	require.Contains(t, got, "No changes (1)")
	// Small skip groups list their names even when there is active work.
	require.Contains(t, got, "skipped-branch")
	require.NotContains(t, got, "skipped-branch — no changes")
	require.Equal(t, 1, strings.Count(got, "current-branch"), "stack and plan must print as one merged list")
}

func TestSimpleSubmitHandlerPrintsClosingSummary(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:    []string{"create-me", "update-me", "skip-me"},
		TrunkBranch: "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{BranchName: "create-me", Action: "create"})
	handler.OnEvent(submitAction.BranchPlanEvent{BranchName: "update-me", Action: "update"})
	handler.OnEvent(submitAction.BranchPlanEvent{BranchName: "skip-me", Skipped: true, SkipReason: "no changes"})
	handler.OnEvent(submitAction.SubmissionStartEvent{Branches: []submitAction.BranchInfo{
		{Name: "create-me", Action: "create"},
		{Name: "update-me", Action: "update"},
	}})
	handler.OnEvent(submitAction.BranchProgressEvent{BranchName: "create-me", Status: submitAction.StatusDone, URL: "https://github.com/x/y/pull/1"})
	handler.OnEvent(submitAction.BranchProgressEvent{BranchName: "update-me", Status: submitAction.StatusDone, URL: "https://github.com/x/y/pull/2"})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeComplete, Duration: 6200 * time.Millisecond})

	got := ansi.Strip(out.String())
	require.Contains(t, got, "✓ 1 created, 1 updated, 1 unchanged (6.2s)")
}

func TestPlanPrinterCollapsesLargeSkipGroups(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)

	branches := []string{"active-one", "skip-a", "skip-b", "skip-c", "skip-d"}
	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:    branches,
		TrunkBranch: "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{BranchName: "active-one", Action: "create"})
	for _, name := range branches[1:] {
		handler.OnEvent(submitAction.BranchPlanEvent{
			BranchName: name,
			Skipped:    true,
			SkipReason: "no changes",
		})
	}
	handler.OnEvent(submitAction.PlanningCompleteEvent{})

	got := ansi.Strip(out.String())
	require.Contains(t, got, "No changes (4)")
	// Groups above the naming threshold collapse to a bare count.
	require.NotContains(t, got, "skip-a")
	require.NotContains(t, got, "skip-d")
}

func TestInteractiveSubmitHandlerPrintsPlanWithoutStartingTUI(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	// A never-started mock runner stands in for a TUI that was never started.
	// Plan output must not depend on the TUI running.
	handler := NewInteractiveSubmitHandler(tui.NewMockRunner(), submitComponent.NewModel(nil), out, SubmitVerbose)
	branch := "jonnii/20260511011552/up-to-date-branch"

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:      []string{branch},
		CurrentBranch: branch,
		TrunkBranch:   "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: branch,
		Skipped:    true,
		SkipReason: "no changes",
		IsCurrent:  true,
	})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeUpToDate, Message: "All PRs up to date"})

	got := ansi.Strip(out.String())
	// A lone branch drops the stack framing: no "Submit plan" header, the
	// branch reads as "name → base".
	require.NotContains(t, got, "Submit plan")
	require.Contains(t, got, "up-to-date-branch → main")
	require.Contains(t, got, "— no changes")
	require.Contains(t, got, "All PRs up to date")
}

func TestSubmitHandlersKeepNativeStackSyncQuiet(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	runner := tui.NewMockRunner()
	interactive := NewInteractiveSubmitHandler(runner, submitComponent.NewModel(nil), out, SubmitVerbose)
	simple := NewSimpleSubmitHandler(out, SubmitCompact)
	for _, action := range []github.StackSyncAction{
		github.StackSyncUnchanged, github.StackSyncCreated, github.StackSyncExtended, github.StackSyncRebuilt,
	} {
		event := submitAction.GitHubStackSyncedEvent{Number: 1, PullRequests: []git.PRNumber{10, 11}, Action: action}
		simple.OnEvent(event)
		interactive.OnEvent(event)
	}
	require.Empty(t, out.String())
}

func TestInteractiveSubmitHandlerBuffersOnlyNativeStackWarnings(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	runner := tui.NewMockRunner()
	interactive := newTestInteractiveSubmitHandler(out, runner, time.Hour)
	runner.Start()
	interactive.OnEvent(submitAction.GitHubStackSyncedEvent{Number: 1, PullRequests: []git.PRNumber{10, 11}, Action: github.StackSyncUnchanged})
	interactive.OnEvent(submitAction.GitHubStackSkippedEvent{Reason: "first skipped component"})
	interactive.OnEvent(submitAction.GitHubStackSkippedEvent{Reason: "second skipped component"})
	require.Empty(t, out.String())
	interactive.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeComplete})

	got := ansi.Strip(out.String())
	require.NotContains(t, got, "native GitHub Stack #")
	require.Contains(t, got, "Skipped native GitHub Stack sync: first skipped component")
	require.Contains(t, got, "Skipped native GitHub Stack sync: second skipped component")
}

func TestPlanPrinterShowsPRNumbersAndEmptyAnnotation(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)
	prNumber := git.PRNumber(1189)

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:    []string{"update-me", "empty-one"},
		TrunkBranch: "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: "update-me", Base: "main", PreviousBase: "old",
		Action:   "update",
		PRNumber: &prNumber,
	})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: "empty-one", Base: "update-me", Draft: true,
		Action: "create",
		Empty:  true,
	})
	handler.OnEvent(submitAction.PlanningCompleteEvent{})

	got := ansi.Strip(out.String())
	require.Contains(t, got, "Submit plan → main")
	require.Contains(t, got, "Will submit (2)")
	require.Contains(t, got, "update-me → main  update #1189 (base was old)")
	require.Contains(t, got, "empty-one → update-me  create (draft)")
	require.Contains(t, got, "(empty)")
}

func TestSimpleSubmitHandlerSoloSubmitDropsStackFraming(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)
	branch := "jonnii/20260511011552/tighten-submit-output"

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:      []string{branch},
		CurrentBranch: branch,
		TrunkBranch:   "main",
		ParentMap:     map[string]string{branch: "main"},
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: branch,
		Action:     "create",
		IsCurrent:  true,
	})
	handler.OnEvent(submitAction.SubmissionStartEvent{
		Branches: []submitAction.BranchInfo{{Name: branch, Action: "create"}},
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: branch,
		Status:     submitAction.StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/1270",
	})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeComplete, Message: "Submit complete"})

	got := ansi.Strip(out.String())
	require.Contains(t, got, "tighten-submit-output → main")
	require.NotContains(t, got, "Submit plan")
	require.NotContains(t, got, "Submitting 1 branch")
	require.NotContains(t, got, "Pull requests")
	require.Contains(t, got, "#1270 created")
	require.Contains(t, got, "https://github.com/getstackit/stackit/pull/1270")
}

func TestSimpleSubmitHandlerOnTrunkGuidance(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)

	handler.OnEvent(submitAction.CompletionEvent{
		Outcome: submitAction.OutcomeOnTrunk,
		Message: "You're on main — nothing to submit from here.",
	})

	got := out.String()
	require.Contains(t, got, "You're on main — nothing to submit from here.")
	require.Contains(t, got, "stackit checkout <branch>")
	require.Contains(t, got, "stackit create")
}

func TestSimpleSubmitHandlerPrintsBranchWarnings(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)

	handler.OnEvent(submitAction.BranchWarningEvent{
		BranchName: "jonnii/20260511011552/add-feature",
		Warning:    "failed to add labels: not found",
	})

	require.Contains(t, out.String(), "add-feature: failed to add labels: not found")
}

func TestSimpleSubmitHandlerStaysQuietOnFailureOutcome(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)

	// The CLI prints the returned error; the handler must not double-report.
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeFailed, Message: "Submit failed"})

	require.NotContains(t, out.String(), "Submit failed")
}

func TestSimpleSubmitHandlerRetainsSuccessOnFailure(t *testing.T) {
	t.Parallel()
	const created = "alice/20260511011552/add-feature"
	const url = "https://github.com/getstackit/stackit/pull/51"
	for _, tc := range []struct {
		name      string
		verbosity SubmitVerbosity
		solo      bool
	}{
		{"compact partial failure", SubmitCompact, false},
		{"verbose partial failure", SubmitVerbose, false},
		{"compact metadata failure", SubmitCompact, true},
		{"verbose metadata failure", SubmitVerbose, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := output.NewTestOutput()
			h := NewSimpleSubmitHandler(out, tc.verbosity)
			names := []string{created}
			branches := []submitAction.BranchInfo{{Name: created, Action: "create"}}
			if !tc.solo {
				names = append(names, "other")
				branches = append(branches, submitAction.BranchInfo{Name: "other", Action: "update"})
			}
			h.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{Branches: names, TrunkBranch: "main"}})
			h.OnEvent(submitAction.SubmissionStartEvent{Branches: branches})
			h.OnEvent(submitAction.BranchProgressEvent{BranchName: created, Status: submitAction.StatusDone, URL: url})
			if !tc.solo {
				h.OnEvent(submitAction.BranchProgressEvent{BranchName: "other", Status: submitAction.StatusError, Error: assert.AnError})
			}
			h.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeFailed, Message: "Submit failed"})

			got := ansi.Strip(out.String())
			require.Equal(t, 1, strings.Count(got, url), got)
			require.Contains(t, got, "#51")
			require.NotContains(t, got, "✓ Opened")
			require.NotContains(t, got, "Submit failed")
		})
	}
}

func TestSimpleSubmitHandlerPrintsOutcomeWhenNothingSubmitted(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitVerbose)
	branch := "jonnii/20260511011552/up-to-date-branch"

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:      []string{branch},
		CurrentBranch: branch,
		TrunkBranch:   "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: branch,
		Skipped:    true,
		SkipReason: "no changes",
	})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeUpToDate, Message: "All PRs up to date"})

	require.Contains(t, out.String(), "All PRs up to date")
}

// SubmitCompact is the default verbosity, so the assertions below cover what
// every non-verbose user sees. Each compact branch in the handler is the "else"
// of a check the SubmitVerbose tests above exercise from the other side.
func TestSimpleSubmitHandlerCompactReportsOutcomeNotPerBranchRows(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitCompact)
	updated := "jonnii/20260511011552/update-me"
	created := "jonnii/20260511011552/add-feature"
	prNumber := git.PRNumber(42)

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:    []string{updated, created},
		TrunkBranch: "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{BranchName: updated, Action: "update", PRNumber: &prNumber})
	handler.OnEvent(submitAction.BranchPlanEvent{BranchName: created, Action: "create"})
	handler.OnEvent(submitAction.PlanningCompleteEvent{})
	handler.OnEvent(submitAction.SubmissionStartEvent{
		Branches: []submitAction.BranchInfo{
			{Name: updated, Action: "update"},
			{Name: created, Action: "create"},
		},
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: updated,
		Status:     submitAction.StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/42",
	})
	handler.OnEvent(submitAction.BranchProgressEvent{
		BranchName: created,
		Status:     submitAction.StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/51",
	})
	handler.OnEvent(submitAction.CompletionEvent{
		Outcome:  submitAction.OutcomeComplete,
		Message:  "Submit complete",
		Duration: 2 * time.Second,
	})

	got := ansi.Strip(out.String())
	require.Contains(t, got, "● Will open 1 PR · update 1 PR")
	require.Contains(t, got, "Submitting 2 PRs...")
	require.Contains(t, got, "✓ Opened 1 PR · updated 1 PR")
	// Only the created PR's URL is worth pasting; the updated one is not.
	require.Contains(t, got, "https://github.com/getstackit/stackit/pull/51")
	require.NotContains(t, got, "https://github.com/getstackit/stackit/pull/42")
	// Compact output preserves PR identity without repeating the full plan.
	require.NotContains(t, got, "Submit plan")
	require.NotContains(t, got, "Will submit (2)")
	require.Contains(t, got, "update-me  #42 updated")
	require.Contains(t, got, "add-feature  #51  https://")
}

func TestSimpleSubmitHandlerCompactStaysSilentWhenNothingToSubmit(t *testing.T) {
	t.Parallel()

	out := output.NewTestOutput()
	handler := NewSimpleSubmitHandler(out, SubmitCompact)
	branch := "jonnii/20260511011552/up-to-date-branch"

	handler.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{
		Branches:      []string{branch},
		CurrentBranch: branch,
		TrunkBranch:   "main",
	}})
	handler.OnEvent(submitAction.BranchPlanEvent{
		BranchName: branch,
		Skipped:    true,
		SkipReason: "no changes",
	})
	handler.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeUpToDate, Message: "Nothing to submit"})

	got := ansi.Strip(out.String())
	// An all-skipped plan has no work to describe, so compactSummary is empty
	// and the outcome line carries the whole message.
	require.NotContains(t, got, "●")
	require.Contains(t, got, "Nothing to submit")
}

func TestRegenerateNeedsConfirm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		flags       submitFlags
		interactive bool
		want        bool
	}{
		{name: "interactive regenerate confirms", flags: submitFlags{regenerate: true}, interactive: true, want: true},
		{name: "non-interactive regenerate does not prompt", flags: submitFlags{regenerate: true}, interactive: false, want: false},
		{name: "dry run writes nothing", flags: submitFlags{regenerate: true, opts: submitAction.Options{DryRun: true}}, interactive: true, want: false},
		{name: "json cannot prompt", flags: submitFlags{regenerate: true, jsonOutput: true}, interactive: true, want: false},
		{name: "plain submit is unchanged", flags: submitFlags{}, interactive: true, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, regenerateNeedsConfirm(&tt.flags, tt.interactive))
		})
	}
}

func TestCompactSubmitExplainsUpdateOnlySkip(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	h := NewSimpleSubmitHandler(out, SubmitCompact)
	h.OnEvent(submitAction.BranchPlanEvent{BranchName: "web", IsCurrent: true, Skipped: true, SkipReason: "no existing PR"})
	h.OnEvent(submitAction.PlanningCompleteEvent{})
	h.OnEvent(submitAction.CompletionEvent{Outcome: submitAction.OutcomeUpToDate})
	require.Contains(t, out.String(), "web")
	require.Contains(t, out.String(), "no existing PR")
	require.NotContains(t, out.String(), "Nothing to submit")
	require.Zero(t, h.plan.skippedCount())
}

func TestInteractiveSubmitRowsFallBackToFullNamesOnCollision(t *testing.T) {
	t.Parallel()
	alice := "alice/20260901000000/fix-tests"
	bob := "bob/20260905000000/fix-tests"
	docs := "carol/20260906000000/docs"
	model := submitComponent.NewModel(nil)
	h := NewInteractiveSubmitHandler(tui.NewMockRunner(), model, output.NewTestOutput(), SubmitCompact)
	h.OnEvent(submitAction.StackDisplayEvent{Stack: submitAction.StackSnapshot{Branches: []string{alice, bob, docs}, TrunkBranch: "main"}})
	h.OnEvent(submitAction.SubmissionStartEvent{Branches: []submitAction.BranchInfo{
		{Name: bob, Action: "update"},
		{Name: docs, Action: "create"},
	}})

	require.Equal(t, bob, model.Items[0].DisplayName, "bob's short name is shared with alice")
	require.Equal(t, "docs", model.Items[1].DisplayName)
	row := ansi.Strip(submitComponent.FormatCompactRow(model.Items[0], 120, "*", submitComponent.DefaultStyles()))
	require.Contains(t, row, bob)
}
