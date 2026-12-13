package submit

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/getstackit/stackit/internal/tui/core"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestFormatCompactRowOmitsInlineURL(t *testing.T) {
	t.Parallel()

	row := FormatCompactRow(Item{
		BranchName: "jonnii/20260511011552/guard-runner.repoRoot-reads-with-repoMu-to-fix",
		Action:     ActionUpdate,
		Status:     StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/934",
	}, 60, "", DefaultStyles())

	require.Contains(t, row, "guard-runner")
	require.Contains(t, row, "#934 updated")
	require.NotContains(t, row, "https://github.com/getstackit/stackit/pull/934")
	require.LessOrEqual(t, lipgloss.Width(stripANSIEscape(row)), 60)
}

func TestFormatSoloRowOmitsBranchName(t *testing.T) {
	t.Parallel()

	pr := git.PRNumber(1270)
	row := stripANSIEscape(FormatSoloRow(Item{
		BranchName: "jonnii/20260511011552/tighten-submit-output",
		Action:     ActionCreate,
		Status:     StatusDone,
		PRNumber:   &pr,
		URL:        "https://github.com/getstackit/stackit/pull/1270",
	}, "", DefaultStyles()))

	require.Equal(t, "  ✓ #1270 created", row)
	require.NotContains(t, row, "tighten-submit-output")
}

func TestFormatSoloSummaryShowsRefAndURL(t *testing.T) {
	t.Parallel()

	pr := git.PRNumber(1270)
	summary := FormatSoloSummary([]Item{{
		BranchName: "jonnii/20260511011552/tighten-submit-output",
		Action:     ActionCreate,
		Status:     StatusDone,
		PRNumber:   &pr,
		URL:        "https://github.com/getstackit/stackit/pull/1270",
	}})

	require.Equal(t, "  #1270 created\n  https://github.com/getstackit/stackit/pull/1270", summary)
	require.NotContains(t, summary, "Pull requests")
}

func TestModelSoloDropsHeaderAndName(t *testing.T) {
	t.Parallel()

	pr := git.PRNumber(1270)
	m := NewModel([]Item{{
		BranchName: "jonnii/20260511011552/tighten-submit-output",
		Action:     ActionCreate,
		Status:     StatusDone,
		PRNumber:   &pr,
		URL:        "https://github.com/getstackit/stackit/pull/1270",
	}})
	m.Solo = true

	content := stripANSIEscape(m.content(0))
	require.NotContains(t, content, "Submitting")
	require.NotContains(t, content, "tighten-submit-output")
	require.Contains(t, content, "#1270 created")

	summary := stripANSIEscape(m.completionSummary())
	require.NotContains(t, summary, "Pull requests")
	require.Contains(t, summary, "https://github.com/getstackit/stackit/pull/1270")
}

func TestFormatFinalList(t *testing.T) {
	t.Parallel()

	summary := FormatFinalList([]Item{
		{
			BranchName: "jonnii/20260511011552/guard-runner.repoRoot-reads-with-repoMu-to-fix",
			Action:     ActionUpdate,
			Status:     StatusDone,
			URL:        "https://github.com/getstackit/stackit/pull/934",
		},
		{
			BranchName: "jonnii/20260511011552/add-feature",
			Action:     ActionCreate,
			Status:     StatusDone,
			URL:        "https://github.com/getstackit/stackit/pull/935",
		},
		{
			BranchName: "jonnii/20260511011552/fix-bug",
			Action:     ActionUpdate,
			Status:     StatusError,
			Error:      errors.New("remote rejected"),
		},
	})

	require.Equal(t,
		"\x1b]8;;https://github.com/getstackit/stackit/pull/934\x1b\\✓ guard-runner.repoRoot-reads-with-repoMu-to-fix #934 updated\x1b]8;;\x1b\\\n"+
			// Only the newly created PR prints its raw URL.
			"\x1b]8;;https://github.com/getstackit/stackit/pull/935\x1b\\✓ add-feature #935 created\x1b]8;;\x1b\\\n"+
			"     https://github.com/getstackit/stackit/pull/935\n"+
			"✗ fix-bug — remote rejected",
		summary)
	require.NotContains(t, summary, "Pull requests")
}

func TestModelCompletionSummaryIncludesFailuresAndWarnings(t *testing.T) {
	t.Parallel()

	m := NewModel([]Item{
		{
			BranchName: "jonnii/20260511011552/add-feature",
			Action:     ActionCreate,
			Status:     StatusDone,
			URL:        "https://github.com/getstackit/stackit/pull/935",
		},
		{
			BranchName: "jonnii/20260511011552/fix-bug",
			Action:     ActionUpdate,
			Status:     StatusError,
			Error:      errors.New("failed to push branch: remote rejected"),
		},
	})
	updated, _ := m.Update(WarningMsg{
		BranchName: "jonnii/20260511011552/add-feature",
		Warning:    "failed to add labels",
	})
	m = updated.(*Model)

	summary := m.completionSummary()
	require.Contains(t, summary, "✓ add-feature #935 created")
	require.Contains(t, summary, "✗ fix-bug — failed to push branch: remote rejected")
	require.Contains(t, summary, "⚠️  add-feature: failed to add labels")
}

func TestCompactCompletionPreservesWarnings(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{{BranchName: "feat/web", Action: ActionCreate, Status: StatusDone}})
	m.Verbose = false
	m.Update(WarningMsg{BranchName: "feat/web", Warning: "could not apply reviewer @octo"})

	summary := m.finalSummary(ProgressCompleteMsg{Elapsed: time.Second})
	require.Contains(t, summary, "Opened 1 PR")
	require.Contains(t, summary, "feat/web: could not apply reviewer @octo")
}

func TestSubmitSharedActivity(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{{BranchName: "feat/api", Action: ActionCreate, Status: StatusPending}})
	m.Update(ActivityMsg{Message: "Pushing 1 branch..."})
	require.Contains(t, m.View().Content, "Pushing 1 branch...")
	require.Equal(t, StatusPending, m.Items[0].Status)
	m.Update(ActivityMsg{})
	m.Update(ProgressUpdateMsg{BranchName: "feat/api", Status: StatusSubmitting})
	require.NotContains(t, m.View().Content, "Pushing")
	require.Contains(t, m.View().Content, "creating")
}

func TestSubmitFailureAfterPRCreation(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{{BranchName: "feat/api", Action: ActionCreate, Status: StatusDone, URL: "https://github.com/o/r/pull/1"}})
	m.Verbose = false
	summary := m.finalSummary(ProgressCompleteMsg{Failed: true})
	require.True(t, strings.HasPrefix(summary, "✗ Submit failed: opened 1 PR\n"), summary)
	require.Contains(t, summary, "feat/api #1 created")
	require.NotContains(t, summary, "✓ Opened 1 PR")

	// A failed item already marks the count line; the failure must not add a
	// second marker on top of it.
	m = NewModel([]Item{
		{BranchName: "feat/api", Action: ActionUpdate, Status: StatusDone, URL: "https://github.com/o/r/pull/1"},
		{BranchName: "feat/web", Action: ActionUpdate, Status: StatusError, Error: errors.New("rejected")},
	})
	m.Verbose = false
	summary = m.finalSummary(ProgressCompleteMsg{Failed: true})
	require.True(t, strings.HasPrefix(summary, "✗ Submit failed: updated 1 PR · 1 PR failed\n"), summary)
	require.Equal(t, 1, strings.Count(summary, "Submit failed"))

	require.Equal(t, "✗ Submit failed", NewModel(nil).finalSummary(ProgressCompleteMsg{Failed: true}))
}

func TestFormatCompactRowTruncatesLongErrors(t *testing.T) {
	t.Parallel()

	long := "failed to push branch: " + strings.Repeat("x", 100) + "\nhint: check your remote\nhint: and your credentials"
	row := ansi.Strip(FormatCompactRow(Item{
		BranchName: "jonnii/20260511011552/fix-bug",
		Action:     ActionUpdate,
		Status:     StatusError,
		Error:      errors.New(long),
	}, 80, "", DefaultStyles()))

	require.NotContains(t, row, "\n", "row must stay on one line")
	require.NotContains(t, row, "hint:")
	require.Contains(t, row, "…")
	require.LessOrEqual(t, lipgloss.Width(row), 80, "detail must fit the terminal")
}

func TestCompactRowsRespectDisplayWidth(t *testing.T) {
	t.Parallel()
	for _, width := range []int{1, 20, 40, 80} {
		for _, status := range []Status{StatusPending, StatusSubmitting, StatusSyncing, StatusDone, StatusError} {
			item := Item{BranchName: strings.Repeat("界", 40), Action: ActionCreate, Status: status, Error: errors.New(strings.Repeat("error ", 30))}
			row := FormatCompactRow(item, width, "*", DefaultStyles())
			require.LessOrEqual(t, lipgloss.Width(row), width)
			require.NotContains(t, row, "\n")
		}
	}
}

func TestFormatClosingSummary(t *testing.T) {
	t.Parallel()

	items := []Item{
		{BranchName: "a", Action: ActionCreate, Status: StatusDone},
		{BranchName: "b", Action: ActionUpdate, Status: StatusDone},
		{BranchName: "c", Action: ActionUpdate, Status: StatusDone},
		{BranchName: "d", Action: ActionUpdate, Status: StatusError, Error: errors.New("boom")},
	}

	require.Equal(t,
		"✗ 1 created, 2 updated, 1 failed, 4 unchanged (6.2s)",
		FormatClosingSummary(items, 4, 6200*time.Millisecond))
	require.Equal(t,
		"✓ 1 created (1m23s)",
		FormatClosingSummary(items[:1], 0, 83*time.Second))
	require.Equal(t, "✓ 1 created", FormatClosingSummary(items[:1], 0, 0))
	require.Empty(t, FormatClosingSummary(nil, 0, time.Second))
}

func TestFormatOutcomeSummary(t *testing.T) {
	t.Parallel()

	items := []Item{
		{BranchName: "a", Action: ActionCreate, Status: StatusDone},
		{BranchName: "b", Action: ActionUpdate, Status: StatusDone},
		{BranchName: "c", Action: ActionUpdate, Status: StatusError, Error: errors.New("boom")},
	}

	require.Equal(t,
		"✗ Opened 1 PR · updated 1 PR · 1 PR failed (6.2s)",
		FormatOutcomeSummary(items, 6200*time.Millisecond))
	require.Empty(t, FormatOutcomeSummary(nil, time.Second))
}

func TestFormatPRResults(t *testing.T) {
	t.Parallel()

	items := []Item{
		{BranchName: "a", Action: ActionCreate, Status: StatusDone, URL: "https://github.com/o/r/pull/1"},
		{BranchName: "b", Action: ActionUpdate, Status: StatusDone, URL: "https://github.com/o/r/pull/2"},
		{BranchName: "c", Action: ActionCreate, Status: StatusError, URL: "https://github.com/o/r/pull/3"},
	}

	// Every successful branch retains its PR identity; failures stay separate.
	require.Equal(t, "  a  #1  https://github.com/o/r/pull/1\n  b  #2 updated", ansi.Strip(FormatPRResults(items, PRLinksHyperlink)))
	require.Contains(t, FormatPRResults(items, PRLinksHyperlink), "\x1b]8;;https://github.com/o/r/pull/2")
	require.Equal(t, "  a  #1  https://github.com/o/r/pull/1\n  b  #2 updated", FormatPRResults(items, PRLinksPlain), "plain output carries no escape sequences")
	require.Empty(t, FormatPRResults(items[2:], PRLinksHyperlink))
}

func TestFormatPRResultsBranchNamesByMode(t *testing.T) {
	t.Parallel()
	branch := "alice/20260901000000/fix-tests"
	items := []Item{{BranchName: branch, Action: ActionUpdate, Status: StatusDone, URL: "https://github.com/o/r/pull/2"}}

	// Terminals shorten names; plain output must stay passable to `stackit checkout`.
	require.Equal(t, "  fix-tests  #2 updated", ansi.Strip(FormatPRResults(items, PRLinksHyperlink)))
	require.Equal(t, "  "+branch+"  #2 updated", FormatPRResults(items, PRLinksPlain))
}

func TestTruncateMiddleRespectsDisplayWidth(t *testing.T) {
	t.Parallel()
	for _, s := range []string{strings.Repeat("界", 10), "a" + strings.Repeat("界", 10), strings.Repeat("界", 5) + "abc" + strings.Repeat("界", 5)} {
		for width := 1; width <= 12; width++ {
			got := TruncateMiddle(s, width)
			require.LessOrEqual(t, lipgloss.Width(got), width, "TruncateMiddle(%q, %d) = %q", s, width, got)
		}
	}
	require.Equal(t, "ab…yz", TruncateMiddle("abcdefghijklmnopqrstuvwxyz", 5))
}

func TestFormatFailureSummaryWithoutErrorDetail(t *testing.T) {
	t.Parallel()

	summary := FormatFailureSummary([]Item{
		{
			BranchName: "jonnii/20260511011552/fix-bug",
			Action:     ActionUpdate,
			Status:     StatusError,
		},
	})

	require.Equal(t, "✗ fix-bug — failed", summary)
}

func TestModelPreservesURLAcrossFooterSyncDone(t *testing.T) {
	t.Parallel()

	branch := "jonnii/20260511011552/guard-runner.repoRoot-reads-with-repoMu-to-fix"
	m := NewModel([]Item{{
		BranchName: branch,
		Action:     ActionUpdate,
		Status:     StatusPending,
	}})

	updated, _ := m.Update(ProgressUpdateMsg{
		BranchName: branch,
		Status:     StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/934",
	})
	m = updated.(*Model)
	updated, _ = m.Update(ProgressUpdateMsg{BranchName: branch, Status: StatusSyncing})
	m = updated.(*Model)
	updated, _ = m.Update(ProgressUpdateMsg{BranchName: branch, Status: StatusDone})
	m = updated.(*Model)

	require.Equal(t, "https://github.com/getstackit/stackit/pull/934", m.Items[0].URL)
}

func TestModelCompletionSummaryFallsBackToPlanView(t *testing.T) {
	t.Parallel()

	m := NewModel([]Item{
		{BranchName: "feature-1", Action: ActionUpdate, Status: StatusPending, IsSkipped: true, SkipReason: "no changes"},
		{BranchName: "feature-2", Action: ActionCreate, Status: StatusPending},
	})

	summary := stripANSIEscape(m.completionSummary())
	require.Contains(t, summary, "Submitting 2 branches")
	require.Contains(t, summary, "feature-1")
	require.Contains(t, summary, "no changes")
	require.Contains(t, summary, "feature-2")
	require.Contains(t, summary, "create")
}

func TestModelCompletionSummaryPrefersSubmissionResults(t *testing.T) {
	t.Parallel()

	m := NewModel([]Item{{
		BranchName: "feature-1",
		Action:     ActionUpdate,
		Status:     StatusDone,
		URL:        "https://github.com/getstackit/stackit/pull/934",
	}})

	summary := m.completionSummary()
	require.Contains(t, summary, "✓ feature-1 #934 updated")
	require.NotContains(t, summary, "Submitting")
}

func stripANSIEscape(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestCompactCompletionWarningsOnlyHasNoLeadingBlank(t *testing.T) {
	t.Parallel()
	m := NewModel(nil)
	m.Verbose = false
	m.Warnings = []string{"⚠️  could not apply reviewer @octo"}

	summary := m.finalSummary(ProgressCompleteMsg{Elapsed: time.Second})
	require.Equal(t, "⚠️  could not apply reviewer @octo", summary)
}

func TestCompactResultsRetainBranchOutcomes(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{
		{BranchName: "api", Status: StatusDone, Action: ActionUpdate, URL: "https://github.com/org/repo/pull/50"},
		{BranchName: "web", IsCurrent: true, Status: StatusError, Error: errors.New("rejected")},
		{BranchName: "docs", Status: StatusPending},
	})
	m.Verbose = false
	require.Contains(t, m.View().Content, "2/3")
	require.Contains(t, m.View().Content, "●")
	summary := m.finalSummary(ProgressCompleteMsg{Failed: true})
	require.Contains(t, summary, "api #50 updated")
	require.Contains(t, summary, "\x1b]8;;https://github.com/org/repo/pull/50")
	require.Contains(t, summary, "● ✗ web — rejected")
	require.Contains(t, summary, "docs — PR not attempted")
	require.LessOrEqual(t, lipgloss.Width(FormatCompactRow(Item{BranchName: strings.Repeat("界", 40), Status: StatusDone, Action: ActionCreate}, 32, "", DefaultStyles())), 32)
}

func TestSubmitFailureAfterPRWrite(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{{BranchName: "api", Status: StatusDone, Action: ActionUpdate}})
	require.Contains(t, m.finalSummary(ProgressCompleteMsg{Failed: true}), "Submit failed")
}

func TestLiveRowsFollowActiveBranch(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{
		{BranchName: "first", Status: StatusDone},
		{BranchName: "second", Status: StatusDone},
		{BranchName: "third", Status: StatusDone},
		{BranchName: "active", Status: StatusSubmitting},
		{BranchName: "last", Status: StatusPending},
	})
	m.Height = 6
	require.Contains(t, m.View().Content, "active")
	require.NotContains(t, m.View().Content, "first")
	require.Contains(t, m.content(0), "first")
}

func TestProgressDelayKeepsCancellationVisible(t *testing.T) {
	t.Parallel()
	m := NewModel([]Item{{BranchName: "api", Status: StatusPending}})
	require.NotNil(t, m.Init())
	require.Empty(t, m.View().Content)
	m.Canceling = true
	require.Contains(t, m.View().Content, "Canceling")
	m.Canceling = false
	m.Update(core.ShowProgressMsg{})
	require.NotEmpty(t, m.View().Content)
}
