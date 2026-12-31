package mergestatus

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

func remotePR(t *testing.T, number git.PRNumber, head, base, author string) github.OpenPR {
	t.Helper()
	p := cleanPR(t)
	p.Author.Login = author
	p.Number, p.HeadRefName, p.BaseRefName, p.HeadRefOID, p.Title = number, head, base, head+"-oid", "change "+head
	return p
}

func TestGitHubFirst(t *testing.T) {
	t.Parallel()
	snapshot := engine.NewStackSnapshot("main", "main", []engine.BranchSnapshot{{Name: "main"}}, engine.SortStrategyAlphabetical)
	inv := github.MergeInventory{Viewer: "me", PRs: []github.OpenPR{
		remotePR(t, 3, "top", "middle", "me"), remotePR(t, 1, "root", "main", "other"), remotePR(t, 2, "middle", "root", "other"), remotePR(t, 4, "team", "main", "other"),
	}}
	inv.PRs[0].ReviewDecision = github.ReviewDecisionChangesRequested
	report := Build(snapshot, nil, &inv, false)
	require.Len(t, report.Stacks, 1)
	s := report.Stacks[0]
	require.Equal(t, []string{"root", "middle", "top"}, s.Branches)
	require.Equal(t, 2, s.Drainable)
	require.Equal(t, 1, report.Ready)
	require.Equal(t, 1, report.Blocked)
	require.Equal(t, Waiting, s.Entries[1].State)
	require.Equal(t, "st get 1", s.Next())
	require.Contains(t, report.Text(), "waiting on #1")
	require.Len(t, Build(snapshot, nil, &inv, true).Stacks, 2)
}

func TestLocalEnrichment(t *testing.T) {
	t.Parallel()
	snapshot := engine.NewStackSnapshot("main", "main", []engine.BranchSnapshot{
		{Name: "main"}, {Name: "base", Parent: "main"}, {Name: "tip", Parent: "base"}, {Name: "local", Parent: "tip"},
	}, engine.SortStrategyAlphabetical)
	inv := github.MergeInventory{Viewer: "me", PRs: []github.OpenPR{remotePR(t, 1, "base", "main", "me"), remotePR(t, 2, "tip", "base", "me")}}
	tips := engine.RevisionMap{"base": "base-oid", "tip": "tip-oid"}
	report := Build(snapshot, tips, &inv, false)
	require.Len(t, report.Stacks, 1)
	require.Equal(t, 1, report.Incomplete)
	require.Equal(t, Unpublished, report.Stacks[0].Entries[2].State)
	require.Equal(t, "st merge drain --count 2 --branch tip", report.Stacks[0].Next())
	tips["tip"] = "different"
	report = Build(snapshot, tips, &inv, false)
	require.Equal(t, 1, report.Stacks[0].Drainable)
	require.Equal(t, "st merge next --branch base", report.Stacks[0].Next())
	require.Zero(t, Build(snapshot, tips, nil, false).Ready)
}

func TestForkAndCycles(t *testing.T) {
	t.Parallel()
	snapshot := engine.NewStackSnapshot("main", "main", []engine.BranchSnapshot{{Name: "main"}, {Name: "topic", Parent: "main"}}, engine.SortStrategyAlphabetical)
	inv := github.MergeInventory{PRs: []github.OpenPR{remotePR(t, 1, "topic", "main", "other"), remotePR(t, 2, "a", "b", "other"), remotePR(t, 3, "b", "a", "other")}}
	inv.PRs[0].IsCrossRepository = true
	report := Build(snapshot, nil, &inv, true)
	require.Len(t, report.Stacks, 3)
	require.False(t, report.Stacks[0].Entries[0].Local)
	require.Equal(t, 1, report.Unknown)
	require.Equal(t, 1, report.Incomplete)
}

func TestWorktreePRBases(t *testing.T) {
	t.Parallel()
	snapshot := engine.NewStackSnapshot("main", "main", []engine.BranchSnapshot{
		{Name: "main"},
		{Name: "source-anchor", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor},
		{Name: "api", Parent: "source-anchor"},
		{Name: "dependent", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor, WorktreeBase: "api"},
		{Name: "ui", Parent: "dependent"},
	}, engine.SortStrategyAlphabetical)
	inv := github.MergeInventory{Viewer: "me", PRs: []github.OpenPR{
		remotePR(t, 1, "api", "main", "me"), remotePR(t, 2, "ui", "api", "me"),
	}}
	tips := engine.RevisionMap{"api": "api-oid", "ui": "ui-oid"}
	report := Build(snapshot, tips, &inv, false)
	require.Len(t, report.Stacks, 1)
	stack := report.Stacks[0]
	require.Equal(t, "main", stack.Entries[0].LocalBase)
	require.Equal(t, "api", stack.Entries[1].LocalBase)
	require.Empty(t, stack.Blockers)
	require.Equal(t, "shippable", stack.Status)
	require.Equal(t, 2, stack.Drainable)
	require.Contains(t, report.Text(), "st merge drain --count 2 --branch ui")

	inv.PRs = inv.PRs[:1]
	report = Build(snapshot, tips, &inv, false)
	require.Len(t, report.Stacks, 1)
	require.Equal(t, []string{"api", "ui"}, report.Stacks[0].Branches)
	child := report.Stacks[0].Entries[1]
	require.Equal(t, "api", child.Base)
	require.Equal(t, git.PRNumber(1), child.Parent)
	require.Equal(t, Unpublished, child.State)

	offline := Build(snapshot, tips, nil, false)
	require.Len(t, offline.Stacks, 1)
	require.Equal(t, []string{"api", "ui"}, offline.Stacks[0].Branches)
}
