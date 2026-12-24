package merge

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/pr"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestExternalReservation(t *testing.T) {
	ctx := t.Context()
	s := scenario.NewRemoteScenario(t).WithStack(map[string]string{"topic": "main"})
	e := External{deps: Deps{Engine: s.Engine}, git: s.Git, remote: "origin", repo: "org/project"}
	require.NoError(t, e.start(ctx))
	base, err := e.trunk(ctx)
	require.NoError(t, err)
	tip, err := s.Git.Run(ctx, "rev-parse", "topic")
	require.NoError(t, err)
	m := pr.Member{Revision: pr.Revision{Branch: "topic", SHA: tip}, PR: 10, Base: "main"}
	require.False(t, e.matches(&github.PullRequestInfo{Number: 10, Head: m.Branch, Base: m.Base, HeadSHA: m.SHA}, m))
	p := e.Result.Preparation
	p.Base.SHA = base
	p.Members = []pr.Member{m}
	tree, err := e.mergeTree(ctx, p)
	require.NoError(t, err)
	sha, err := s.Git.Run(ctx, "commit-tree", tree, "-p", base, "-p", tip, "-m", p.Trailer())
	require.NoError(t, err)
	candidate := Candidate{Revision: pr.Revision{Branch: p.UtilityBranch(), SHA: sha}}
	got, err := e.readCandidate(ctx, candidate)
	require.NoError(t, err)
	require.Equal(t, p, got)
	before, err := e.snapshot(ctx, p)
	require.NoError(t, err)
	_, err = e.editLocks(ctx, before, p, false)
	require.Error(t, err, "missing PR metadata")
	ref := git.MetadataRefName(m.Branch)
	meta := git.NewMeta().WithPrInfo(&git.PrInfoPersistence{Number: &m.PR})
	edits := lockEdits{remote: map[string]*git.Meta{ref: meta}}
	require.NoError(t, e.applyLocks(ctx, before, edits, &candidate))
	after, err := e.snapshot(ctx, p)
	require.NoError(t, err)
	require.NotEmpty(t, after.remote[ref])
	before.remote[ref] = ""
	edits.remote[ref] = meta.WithLockReason(git.LockReasonUser)
	require.Error(t, e.applyLocks(ctx, before, edits, nil), "stale lease")
	_, err = memberLock(edits.remote[ref], m, candidate.Branch, false)
	require.Error(t, err)
	preserved, err := memberLock(edits.remote[ref], m, candidate.Branch, true)
	require.NoError(t, err)
	require.Equal(t, git.LockReasonUser, preserved.GetLockReason())
	candidate.SHA = strings.Repeat("b", 40)
	_, err = e.readCandidate(ctx, candidate)
	require.Error(t, err)
}
