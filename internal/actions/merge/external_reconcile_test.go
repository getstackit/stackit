package merge

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/pr"
)

func (f *queueForge) ClosePullRequest(_ context.Context, n git.PRNumber) error {
	if n == f.failClose {
		return errors.New("interrupted after footer")
	}
	f.pulls[n].State = git.PRStateClosed
	return nil
}

func acceptCandidate(Candidate) error { return nil }

func TestExternalFinalize(t *testing.T) {
	e, f := queueFixture(t)
	ctx := t.Context()
	f.pulls[103].Body = "Author text"
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	c := *e.Result.Consolidation
	input := Candidate{Revision: c.Revision, PR: c.PR}
	input.Branch = ""
	require.Error(t, e.Reconcile(ctx, input, false, acceptCandidate))
	require.Equal(t, "not_landed", e.Result.Code)
	run := func(args ...string) string { return fixtureGit(t, e.git, args...) }
	tree := run("rev-parse", c.SHA+"^{tree}")
	same := run("commit-tree", tree, "-p", "main", "-m", "identical tree")
	run("push", "origin", same+":refs/heads/main")
	require.Error(t, e.Reconcile(ctx, input, false, acceptCandidate))
	require.Equal(t, "not_landed", e.Result.Code)
	landed := run("commit-tree", tree, "-p", same, "-p", c.SHA, "-m", "queue merge")
	later := run("commit-tree", tree, "-p", landed, "-m", "later")
	run("push", "origin", later+":refs/heads/main", ":"+headRef(c.Branch))
	dir := filepath.Join(t.TempDir(), "clone")
	run("clone", "--no-local", "--branch", "main", run("remote", "get-url", "origin"), dir)
	fresh := git.NewRunnerWithPath(dir, nil)
	eng, err := engine.NewEngine(ctx, engine.Options{Trunk: "main", Git: fresh, RepoRoot: dir})
	require.NoError(t, err)
	e = &External{git: fresh, client: f, remote: "origin", repo: fixtureRepo, deps: Deps{Engine: eng}}
	before := run("ls-remote", "origin")
	require.NoError(t, e.Inspect(ctx, Candidate{Revision: pr.Revision{Branch: "b"}}))
	require.Equal(t, "landed", e.Result.State)
	require.Equal(t, "unknown", e.Result.Queue)
	require.Contains(t, e.Result.Command, "finalize --pr 123 --head "+c.SHA)
	require.Len(t, e.Result.Results, 6)
	require.True(t, e.Result.Results[0].Locked)
	require.Equal(t, before, run("ls-remote", "origin"))
	require.Empty(t, run("for-each-ref", git.MetadataRefPrefix))
	require.Error(t, e.Reconcile(ctx, input, true, acceptCandidate))
	require.Equal(t, "already_landed", e.Result.Code)
	wrong := input
	wrong.SHA = same
	require.Error(t, e.Reconcile(ctx, wrong, false, acceptCandidate))
	require.Equal(t, mismatch, e.Result.Code)
	f.pulls[102].State = git.PRStateMerged
	f.pulls[103].State = git.PRStateClosed
	f.pulls[104].HeadSHA = later
	f.failClose = 105
	require.Error(t, e.Reconcile(ctx, input, false, acceptCandidate))
	require.Equal(t, "cleanup_incomplete", e.Result.Code)
	require.Equal(t, "failed", e.Result.Results[4].Action)
	require.NoError(t, e.Inspect(ctx, input))
	require.Equal(t, "close", e.Result.Results[4].Action)
	require.Equal(t, "preserve_changed", e.Result.Results[3].Action)
	f.failClose = 0
	for range 2 {
		require.NoError(t, e.Reconcile(ctx, input, false, acceptCandidate))
		require.Equal(t, "finalized", e.Result.State)
		require.Equal(t, "already_merged", e.Result.Results[1].Action)
		require.Equal(t, "already_closed", e.Result.Results[2].Action)
		require.Equal(t, "preserved_changed", e.Result.Results[3].Action)
		require.Equal(t, git.PRStateOpen, f.pulls[104].State)
		require.Equal(t, later, run("rev-parse", "HEAD"))
		require.True(t, strings.HasSuffix(f.pulls[103].Body, "Author text"))
		require.NotContains(t, f.pulls[104].Body, "Landed through")
		require.Equal(t, git.PRStateMerged, f.pulls[102].State)
		for _, n := range []git.PRNumber{101, 102, 103, 105, 106} {
			require.True(t, strings.HasPrefix(f.pulls[n].Body, "> **Landed through #123**"))
			require.Contains(t, f.pulls[n].Body, c.SHA)
			require.Contains(t, f.pulls[n].Body, f.pulls[n].HeadSHA)
			require.Equal(t, 1, strings.Count(f.pulls[n].Body, "Landed through"))
		}
		for _, n := range []git.PRNumber{101, 105, 106} {
			require.Equal(t, git.PRStateClosed, f.pulls[n].State)
		}
	}
}

func TestExternalAbort(t *testing.T) {
	e, f := queueFixture(t)
	ctx := t.Context()
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	c := *e.Result.Consolidation
	for range 2 {
		require.NoError(t, e.Reconcile(ctx, clearBranch(c), true, acceptCandidate))
		require.Equal(t, "aborted", e.Result.State)
		require.NoError(t, e.Inspect(ctx, Candidate{PR: c.PR}))
		require.Equal(t, "aborted", e.Result.State)
		require.Equal(t, c.SHA, e.Result.UtilityHead)
		require.False(t, e.Result.Results[0].Locked)
		require.Equal(t, git.PRStateClosed, f.pulls[c.PR].State)
		for _, m := range e.Result.Members {
			require.Equal(t, git.PRStateOpen, f.pulls[m.PR].State)
			require.Empty(t, f.pulls[m.PR].Body)
		}
	}
}

func TestExternalAbortAfterSync(t *testing.T) {
	e, f := queueFixture(t)
	ctx := t.Context()
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	c := *e.Result.Consolidation
	members := e.Result.Members

	// A routine sync refreshes PR info from GitHub in a fresh process.
	eng, err := engine.NewEngine(ctx, engine.Options{Trunk: "main", Git: e.git, RepoRoot: e.deps.RepoRoot})
	require.NoError(t, err)
	updates := map[string]*engine.PrInfo{}
	for _, m := range members {
		updates[m.Branch] = actions.RefreshedPR(eng.GetBranch(m.Branch), f.pulls[m.PR])
	}
	require.NoError(t, eng.BatchUpsertPrInfo(ctx, updates))

	require.NoError(t, e.Reconcile(ctx, clearBranch(c), true, acceptCandidate))
	require.Equal(t, "aborted", e.Result.State)
	require.NoError(t, e.Inspect(ctx, Candidate{PR: c.PR}))
	require.Equal(t, "aborted", e.Result.State)
	require.Equal(t, c.SHA, e.Result.UtilityHead)
	require.False(t, e.Result.Results[0].Locked)
	for _, m := range members {
		sha := fixtureGit(t, e.git, "rev-parse", git.MetadataRefName(m.Branch))
		meta, err := e.metadata(ctx, sha)
		require.NoError(t, err)
		require.Equal(t, git.LockReasonNone, meta.GetLockReason(), m.Branch)
		info := meta.GetPrInfo()
		require.True(t, info.MergeBranch == nil || *info.MergeBranch == "", m.Branch)
	}
}

func clearBranch(c Candidate) Candidate { c.Branch = ""; return c }
