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
	failCreate   bool
	afterCreate  func()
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
	if f.failCreate {
		return nil, errors.New("interrupted before PR creation")
	}
	f.creates++
	require.False(f.t, opts.Draft)
	require.Equal(f.t, "main", opts.Base)
	require.Contains(f.t, opts.Body, "external queue")
	raw, err := f.runner.Run(ctx, "ls-remote", "origin", headRef(opts.Head))
	require.NoError(f.t, err)
	n := git.PRNumber(122 + f.creates)
	f.pulls[n] = &github.PullRequestInfo{Number: n, Body: opts.Body, Head: opts.Head, Base: opts.Base, HeadSHA: strings.Fields(raw)[0], HeadRepo: fixtureRepo, BaseRepo: fixtureRepo, State: git.PRStateOpen, HTMLURL: "https://github.com/" + fixtureRepo + fmt.Sprintf("/pull/%d", n)}
	if f.afterCreate != nil {
		f.afterCreate()
	}
	if f.loseResponse {
		return nil, errors.New("lost response")
	}
	return f.GetPullRequest(ctx, n)
}
func (f *queueForge) UpdatePullRequest(_ context.Context, n git.PRNumber, opts github.UpdatePROptions) ([]string, error) {
	require.Nil(f.t, opts.Base)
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
	s := scenario.NewRemoteScenario(t)
	s.CreateBranchFromQuiet("anchor", "main").TrackBranch("anchor", "main")
	parent := "anchor"
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		s.CreateBranchFromQuiet(name, parent).CommitChange(name, "change "+name).TrackBranch(name, parent)
		parent = name
	}
	s.Rebuild()
	require.NoError(t, s.Engine.SetBranchType(t.Context(), s.Engine.GetBranch("anchor"), git.BranchTypeWorktreeAnchor))
	s.CreateBranchFromQuiet("side", "a").CommitChange("side", "side").TrackBranch("side", "a")
	s.CreateBranchFromQuiet("extra", "f").CommitChange("extra", "extra").TrackBranch("extra", "f").Rebuild()
	f := &queueForge{t: t, runner: s.Git, pulls: map[git.PRNumber]*github.PullRequestInfo{}}
	updates := map[string]*engine.PrInfo{}
	parent = "main"
	for i, name := range []string{"a", "b", "c", "d", "e", "f"} {
		n := git.PRNumber(101 + i)
		sha := fixtureGit(t, s.Git, "rev-parse", name)
		f.pulls[n] = &github.PullRequestInfo{Number: n, Head: name, Base: parent, HeadSHA: sha, HeadRepo: fixtureRepo, BaseRepo: fixtureRepo, State: git.PRStateOpen}
		updates[name] = &engine.PrInfo{Number: &n, Base: parent, State: git.PRStateOpen}
		parent = name
	}
	fixtureGit(t, s.Git, "push", "origin", "a", "b", "c", "d", "e", "f")
	require.NoError(t, s.Engine.BatchUpsertPrInfo(t.Context(), updates))
	dir := filepath.Join(t.TempDir(), "linked")
	fixtureGit(t, s.Git, "worktree", "add", dir, "f")
	runner := git.NewRunnerWithPath(dir, nil)
	eng, err := engine.NewEngine(t.Context(), engine.Options{Trunk: "main", Git: runner, RepoRoot: dir})
	require.NoError(t, err)
	deps := Deps{Engine: eng, RepoRoot: dir, Out: s.Context.Output, GitHub: func() github.Client { return f }}
	return &External{deps: deps, client: f, repo: fixtureRepo, git: runner, remote: "origin"}, f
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
	require.NoError(t, e.Prepare(ctx, "", true, nil))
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

func TestExternalInterruptedPublication(t *testing.T) {
	for _, abort := range []bool{true, false} {
		t.Run(fmt.Sprintf("abort=%t", abort), func(t *testing.T) {
			e, f := queueFixture(t)
			ctx := t.Context()
			f.failCreate = true
			require.Error(t, e.Prepare(ctx, "f", false, acceptPlan))
			c := *e.Result.Consolidation
			require.NotEmpty(t, c.SHA)
			require.Zero(t, c.PR)
			require.NoError(t, e.Inspect(ctx, c))
			require.Contains(t, e.Result.Command, "abort --branch "+c.Branch+" --head "+c.SHA)
			f.failCreate = false
			if abort {
				for range 2 {
					require.NoError(t, e.Reconcile(ctx, c, true, acceptCandidate))
				}
				require.Error(t, e.Prepare(ctx, "f", false, acceptPlan))
				require.Zero(t, f.creates)
			} else {
				require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
				require.Equal(t, c.SHA, e.Result.Consolidation.SHA)
				require.Equal(t, 1, f.creates)
			}
		})
	}
}

func TestExternalRechecksAfterPublication(t *testing.T) {
	e, f := queueFixture(t)
	f.afterCreate = func() { f.pulls[102].Base = "main" }
	require.Error(t, e.Prepare(t.Context(), "f", false, acceptPlan))
	require.Equal(t, changed, e.Result.Code)
	require.Equal(t, git.PRNumber(102), e.Result.MemberPR)
	require.Equal(t, git.PRNumber(123), e.Result.Consolidation.PR)
	require.Equal(t, git.PRStateOpen, f.pulls[123].State)
}

func TestExternalOverlappingAttempts(t *testing.T) {
	e, f := queueFixture(t)
	ctx := t.Context()
	other := *e
	// Interleave two plans at the confirmation boundary, so both initially
	// observe an unused utility branch and the same unlocked member refs.
	err := e.Prepare(ctx, "f", false, func(*Plan) error {
		return other.Prepare(ctx, "f", false, acceptPlan)
	})
	if err != nil {
		require.True(t, e.Result.Retryable, err.Error())
	}
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	require.Equal(t, other.Result.Consolidation, e.Result.Consolidation)
	require.Equal(t, 1, f.creates)
	require.Error(t, e.Prepare(ctx, "c", false, acceptPlan))
	require.Equal(t, "already_preparing", e.Result.Code)
}

func TestExternalTrunkAdvance(t *testing.T) {
	e, _ := queueFixture(t)
	ctx := t.Context()
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	initial := e.Result
	run := func(args ...string) string { return fixtureGit(t, e.git, args...) }
	next := run("commit-tree", run("rev-parse", "main^{tree}"), "-p", "main", "-m", "advance")
	run("push", "origin", next+":refs/heads/main")
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	require.Equal(t, initial.Base, e.Result.Base)
	require.Equal(t, initial.Consolidation, e.Result.Consolidation)
}

func TestExternalConflict(t *testing.T) {
	e, f := queueFixture(t)
	run := func(args ...string) string { return fixtureGit(t, f.runner, args...) }
	run("switch", "main")
	name := run("diff", "--name-only", "main", "a")
	root := run("rev-parse", "--show-toplevel")
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte("conflict"), 0600))
	run("add", name)
	run("commit", "-m", "conflicting trunk")
	run("push", "origin", "main")
	before := run("ls-remote", "origin")
	require.Error(t, e.Prepare(t.Context(), "f", false, acceptPlan))
	require.Equal(t, "merge_conflict", e.Result.Code)
	require.Equal(t, before, run("ls-remote", "origin"))
	require.Zero(t, f.creates)
}
