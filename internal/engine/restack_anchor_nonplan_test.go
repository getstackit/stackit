package engine_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// These cover the non-plan RestackBranches path — the one reached by
// `continue`, `delete`, `squash`, `absorb`, `pluck` and `insert`, as opposed to
// the `restack` command's PlanRestack path. #1488 fixed worktree-anchor
// handling only in the plan; this is the sibling path (#1493).
//
// A faithful anchor is built by hand rather than with WithStack: a real
// worktree anchor holds no commits of its own (it marks where trunk was when
// the worktree was created), and WithStack commits on every branch it makes.
// That difference is the whole bug — a commit-less anchor is an ancestor of
// trunk, so the landed check treats it as already merged.
func withWorktreeAnchor(t *testing.T, s *scenario.Scenario) {
	t.Helper()
	s.CreateBranchFromQuiet("anchor", "main").Rebuild()
	s.TrackBranch("anchor", "main")
	require.NoError(t, s.Engine.SetBranchType(t.Context(), s.Engine.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
}

// TestRestackBranchesFastForwardsWorktreeAnchor covers the ordering half of
// #1493. An anchor holds no commits, so it is always an ancestor of trunk and
// branchLanded reports it as landed — returning "unneeded" before the
// fast-forward handler further down is ever reached. The anchor then never
// moves, and every consumer measuring a child against it drifts with each
// trunk advance.
func TestRestackBranchesFastForwardsWorktreeAnchor(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	withWorktreeAnchor(t, s)

	oldSHA, err := s.Engine.GetBranch("anchor").Revision(t.Context())
	require.NoError(t, err)

	s.Checkout("main").Commit("main update").Rebuild()
	trunkSHA, err := s.Engine.Trunk().Revision(t.Context())
	require.NoError(t, err)
	require.NotEqual(t, oldSHA, trunkSHA)

	_, err = s.Engine.RestackBranches(t.Context(), engine.BranchesOf(s.Engine.GetBranch("anchor")), engine.RestackOpts{})
	require.NoError(t, err)

	anchorSHA, err := s.Scene.Repo.GetBranchSHA("anchor")
	require.NoError(t, err)
	require.Equal(t, trunkSHA, anchorSHA,
		"anchor must fast-forward to trunk on the non-plan path too")
}

// TestRestackBranchesDoesNotReplayTrunkOntoAnchorChild covers the rebase-range
// half. Restacking a child of an anchor rebases onto trunk's tip but measures
// the other end of the range against the stale anchor, so trunk commits can
// fall inside the replay range. .claude/rules/multiplayer-safety.md requires
// <trunk>..<branch> to equal exactly the branch's own commits.
//
// Two rounds: one restack alone is fine, because the recorded revision really
// is where the branch is based. The second is where a stale anchor bites.
func TestRestackBranchesDoesNotReplayTrunkOntoAnchorChild(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	withWorktreeAnchor(t, s)

	s.CreateBranchFromQuiet("feature", "anchor").
		CommitChange("feature", "feat: feature").
		Rebuild()
	s.TrackBranch("feature", "anchor")

	for round, msg := range []string{"trunk one", "trunk two"} {
		s.Checkout("main").Commit(msg).Rebuild()

		_, err := s.Engine.RestackBranches(t.Context(), engine.BranchesOf(s.Engine.GetBranch("feature")), engine.RestackOpts{})
		require.NoError(t, err)

		require.Equal(t, 1, s.BranchCommitCount("feature"),
			"round %d: feature must contain only its own commit, not replayed trunk commits", round+1)
	}
}

// TestRestackBranchesMissingRecordedRevDoesNotReplayTrunk probes the remaining
// half of #1493: the merge-base operand at restack_impl.go:337/343 is the stale
// anchor rather than trunk. The `oldParentRev != ""` branch cannot reach it --
// an anchor holds no commits, so its recorded revision is always a trunk commit
// and therefore always an ancestor of a branch descended from trunk. The empty
// branch can: with no recorded revision, merge-base is taken against the
// anchor's stale tip while the rebase target is trunk, so every trunk commit
// between the two falls inside the replay range.
func TestRestackBranchesMissingRecordedRevDoesNotReplayTrunk(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	withWorktreeAnchor(t, s)

	s.CreateBranchFromQuiet("feature", "anchor").
		CommitChange("feature", "feat: feature").
		Rebuild()
	s.TrackBranch("feature", "anchor")

	// Trunk advances and feature is restacked onto it, leaving the anchor stale.
	s.Checkout("main").Commit("trunk one").Rebuild()
	_, err := s.Engine.RestackBranches(t.Context(), engine.BranchesOf(s.Engine.GetBranch("feature")), engine.RestackOpts{})
	require.NoError(t, err)

	// Legacy on-disk stack: no recorded parent revision.
	meta, err := s.Metadata.ReadMetadata(t.Context(), "feature").One()
	require.NoError(t, err)
	require.NoError(t, s.Metadata.WriteMetadata(t.Context(), "feature", meta.WithParentBranchRevision(nil)))
	require.NoError(t, s.Engine.Rebuild(t.Context(), "main"))

	s.Checkout("main").Commit("trunk two").Rebuild()
	_, err = s.Engine.RestackBranches(t.Context(), engine.BranchesOf(s.Engine.GetBranch("feature")), engine.RestackOpts{})
	require.NoError(t, err)

	require.Equal(t, 1, s.BranchCommitCount("feature"),
		"feature must contain only its own commit, not trunk commits replayed from a stale anchor merge-base")
}

func TestRestackBranchesPreservesAnchorCommitOnEmptyChild(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"", "main"} {
		t.Run("base="+base, func(t *testing.T) {
			t.Parallel()
			assertRestackBranchesPreservesAnchorCommit(t, base)
		})
	}
}

func assertRestackBranchesPreservesAnchorCommit(t *testing.T, base string) {
	t.Helper()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	withWorktreeAnchor(t, s)
	ctx := t.Context()
	if base != "" {
		require.NoError(t, s.Engine.SetWorktreeBase(ctx, "anchor", base))
	}
	s.Checkout("anchor").CommitChange("anchor.txt", "local anchor commit").
		CreateBranchFromQuiet("child", "anchor").Rebuild().TrackBranch("child", "anchor")
	anchor, child := s.Engine.GetBranch("anchor"), s.Engine.GetBranch("child")
	oldChild, err := child.Revision(ctx)
	require.NoError(t, err)

	result, err := s.Engine.RestackBranches(ctx, engine.BranchesOf(anchor, child), engine.RestackOpts{})
	require.NoError(t, err)
	require.Equal(t, engine.RestackDone, result.Results["anchor"].Result)
	require.Equal(t, engine.RestackUnneeded, result.Results["child"].Result)
	childRev, err := child.Revision(ctx)
	require.NoError(t, err)
	require.Equal(t, oldChild, childRev)

	s.Checkout("main").Commit("advance trunk")
	_, err = s.Engine.RestackBranches(ctx, engine.BranchesOf(anchor, child), engine.RestackOpts{})
	require.NoError(t, err)
	require.Equal(t, 1, s.BranchCommitCount("child"))
}

func TestRestackBranchesPreservesDependentAnchorCommitAfterSourceRewrites(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	ctx := t.Context()
	s.CreateBranchFromQuiet("source", "main").CommitChange("original", "original source").
		Rebuild().TrackBranch("source", "main")
	s.CreateBranchFromQuiet("anchor", "source").Rebuild().TrackBranch("anchor", "main")
	anchor := s.Engine.GetBranch("anchor")
	require.NoError(t, s.Engine.SetBranchType(ctx, anchor, git.BranchTypeWorktreeAnchor))
	require.NoError(t, s.Engine.SetWorktreeBase(ctx, "anchor", "source"))
	s.CommitChange("local", "local anchor commit").
		CreateBranchFromQuiet("child", "anchor").CommitChange("child", "child commit").
		Rebuild().TrackBranch("child", "anchor")
	s.Checkout("source").CommitChange("advanced", "advance source").Rebuild()
	discarded, err := s.Engine.GetBranch("source").Revision(ctx)
	require.NoError(t, err)
	_, err = s.Engine.RestackBranches(ctx, engine.BranchesOf(s.Engine.GetBranch("anchor")), engine.RestackOpts{})
	require.NoError(t, err)

	s.RunGit("reset", "--hard", "main").CommitChange("rewritten", "rewrite source").Rebuild()
	_, err = s.Engine.RestackBranches(ctx, engine.BranchesOf(s.Engine.GetBranch("anchor")), engine.RestackOpts{})
	require.NoError(t, err)
	s.RunGit("reset", "--hard", "main")
	s.CommitChange("again", "rewritten source again").Rebuild()
	anchor, child := s.Engine.GetBranch("anchor"), s.Engine.GetBranch("child")
	_, err = s.Engine.RestackBranches(ctx, engine.BranchesOf(anchor), engine.RestackOpts{})
	require.NoError(t, err)
	s.RunGit("reflog", "expire", "--expire=now", "--all").RunGit("prune", "--expire=now")
	_, err = s.Git.Run(ctx, "cat-file", "-e", discarded)
	require.Error(t, err)
	_, err = s.Engine.RestackBranches(ctx, engine.BranchesOf(child), engine.RestackOpts{})
	require.NoError(t, err)

	diff, err := s.Git.Run(ctx, "diff", "--name-only", "source..child")
	require.NoError(t, err)
	require.Equal(t, "child_test.txt\nlocal_test.txt", strings.TrimSpace(diff))
	count, err := s.Git.Run(ctx, "rev-list", "--count", "source..child")
	require.NoError(t, err)
	require.Equal(t, "2", strings.TrimSpace(count))
}
