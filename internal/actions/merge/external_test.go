package merge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

// Embedding a nil client makes any unexpected operation (including merge) panic.
type queueForge struct {
	github.Client
	t            *testing.T
	runner       git.Runner
	pulls        map[git.PRNumber]*github.PullRequestInfo
	creates      int
	loseResponse bool
	failClose    git.PRNumber
}

func (f *queueForge) BatchGetPRChecksStatus(_ context.Context, names []string) (github.ChecksByBranch, error) {
	checks := github.ChecksByBranch{}
	for _, name := range names {
		checks[name] = &github.CheckStatus{Passing: true, State: git.PRStateOpen, ReviewDecision: github.ReviewDecisionReviewRequired}
	}
	return checks, nil
}
func (f *queueForge) GetPullRequest(_ context.Context, n git.PRNumber) (*github.PullRequestInfo, error) {
	if f.pulls[n] == nil {
		return nil, errors.New("unknown PR")
	}
	p := *f.pulls[n]
	return &p, nil
}
func (f *queueForge) GetPullRequestByBranch(ctx context.Context, name string) (*github.PullRequestInfo, error) {
	for n, p := range f.pulls {
		if p.Head == name {
			return f.GetPullRequest(ctx, n)
		}
	}
	return nil, nil
}
func (f *queueForge) CreatePullRequest(ctx context.Context, opts github.CreatePROptions) (*github.PullRequestInfo, error) {
	f.creates++
	require.False(f.t, opts.Draft)
	require.Equal(f.t, "main", opts.Base)
	require.Contains(f.t, opts.Body, "external queue")
	raw, err := f.runner.Run(ctx, "ls-remote", "origin", headRef(opts.Head))
	require.NoError(f.t, err)
	f.pulls[123] = &github.PullRequestInfo{Number: 123, Head: opts.Head, Base: opts.Base, HeadSHA: strings.Fields(raw)[0], HeadRepo: fixtureRepo, BaseRepo: fixtureRepo, State: git.PRStateOpen, HTMLURL: "https://github.com/" + fixtureRepo + "/pull/123"}
	if f.loseResponse {
		return nil, errors.New("lost response")
	}
	return f.GetPullRequest(ctx, 123)
}
func (f *queueForge) UpdatePullRequest(_ context.Context, n git.PRNumber, opts github.UpdatePROptions) ([]string, error) {
	require.Nil(f.t, opts.Base)
	require.Nil(f.t, opts.MergeWhenReady)
	f.pulls[n].Body = *opts.Body
	return nil, nil
}

const fixtureRepo = "example/project"

func fixtureGit(t *testing.T, r git.Runner, args ...string) string {
	t.Helper()
	out, err := r.Run(t.Context(), args...)
	require.NoError(t, err)
	return out
}

func queueFixture(t *testing.T) (*External, *queueForge) {
	t.Helper()
	s := scenario.NewRemoteScenario(t).WithStack(map[string]string{"a": "main", "b": "a", "c": "b", "d": "c", "e": "d", "f": "e", "extra": "f", "side": "a"})
	f := &queueForge{t: t, runner: s.Git, pulls: map[git.PRNumber]*github.PullRequestInfo{}}
	updates := map[string]*engine.PrInfo{}
	parent := "main"
	for i, name := range []string{"a", "b", "c", "d", "e", "f"} {
		n := git.PRNumber(101 + i)
		sha := fixtureGit(t, s.Git, "rev-parse", name)
		f.pulls[n] = &github.PullRequestInfo{Number: n, Head: name, Base: parent, HeadSHA: sha, HeadRepo: fixtureRepo, BaseRepo: fixtureRepo, State: git.PRStateOpen}
		updates[name] = &engine.PrInfo{Number: &n, Base: parent, State: git.PRStateOpen}
		parent = name
	}
	fixtureGit(t, s.Git, "push", "origin", "a", "b", "c", "d", "e", "f")
	require.NoError(t, s.Engine.BatchUpsertPrInfo(t.Context(), updates))
	deps := Deps{Engine: s.Engine, RepoRoot: s.Scene.Dir, Out: s.Context.Output, GitHub: func() github.Client { return f }}
	return &External{deps: deps, client: f, repo: fixtureRepo, git: s.Git, remote: "origin"}, f
}

func acceptPlan(*Plan) error { return nil }

func TestExternalPrepare(t *testing.T) {
	e, f := queueFixture(t)
	ctx := t.Context()
	run := func(args ...string) string { return fixtureGit(t, e.git, args...) }
	require.NoError(t, os.WriteFile(filepath.Join(e.deps.RepoRoot, "dirty"), []byte("keep"), 0600))
	run("add", "dirty")
	status, head := run("status", "--porcelain"), run("rev-parse", "HEAD")
	before := run("ls-remote", "origin")
	require.NoError(t, e.Prepare(ctx, "f", true, nil))
	require.Equal(t, "planned", e.Result.State)
	require.Nil(t, e.Result.Consolidation)
	require.Equal(t, before, run("ls-remote", "origin"))
	f.loseResponse = true
	require.Error(t, e.Prepare(ctx, "f", false, acceptPlan))
	require.Equal(t, incomplete, e.Result.Code)
	require.True(t, e.Result.Retryable)
	sha := e.Result.Consolidation.SHA
	for range 2 {
		require.NoError(t, e.Prepare(ctx, "f", false, func(plan *Plan) error {
			require.Len(t, plan.Steps, 1)
			require.Equal(t, StepConsolidate, plan.Steps[0].StepType)
			return nil
		}))
		require.True(t, e.Result.Reused)
		require.Equal(t, "prepared", e.Result.State)
		require.Equal(t, sha, e.Result.Consolidation.SHA)
	}
	require.Equal(t, 1, f.creates)
	require.Equal(t, status, run("status", "--porcelain"))
	require.Equal(t, head, run("rev-parse", "HEAD"))
	require.Len(t, e.Result.Members, 6)
	for _, m := range e.Result.Members {
		run("merge-base", "--is-ancestor", m.SHA, sha)
		require.Equal(t, 1, strings.Count(f.pulls[m.PR].Body, notice(*e.Result.Consolidation)))
	}
	require.Equal(t, run("rev-parse", "f^{tree}"), run("rev-parse", sha+"^{tree}"))
	require.Equal(t, e.Result.Base.SHA, strings.Fields(run("ls-remote", "origin", "refs/heads/main"))[0])
	data, err := json.MarshalIndent(e.Result, "", "  ")
	require.NoError(t, err)
	t.Logf("fixture\n%s", data)
}

func TestExternalRejectsChangedMembers(t *testing.T) {
	e, f := queueFixture(t)
	for i, change := range []func(*github.PullRequestInfo){
		func(p *github.PullRequestInfo) { p.Draft = true },
		func(p *github.PullRequestInfo) { p.HeadRepo = "fork/project" },
		func(p *github.PullRequestInfo) { p.Base = "main" },
		func(p *github.PullRequestInfo) { p.HeadSHA = strings.Repeat("a", 40) },
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			original := *f.pulls[102]
			change(f.pulls[102])
			require.Error(t, e.Prepare(t.Context(), "f", false, acceptPlan))
			require.Zero(t, f.creates)
			f.pulls[102] = &original
		})
	}
}
