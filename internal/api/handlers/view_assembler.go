package handlers

import (
	"context"

	"github.com/getstackit/stackit/internal/actions/stackview"
	httpcontract "github.com/getstackit/stackit/internal/contracts/http"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// ViewGitHub is the GitHub surface the /view payload reads: CI checks, PR
// titles, and the repo/user identity.
type ViewGitHub interface {
	github.ChecksReader
	github.Identity
	BatchGetPRTitles(ctx context.Context, prNumbers []git.PRNumber) (map[git.PRNumber]string, error)
}

// ViewAssembler builds the combined /view payload.
type ViewAssembler struct {
	eng        engine.DisplayReader
	gh         ViewGitHub
	remote     string
	visibility Visibility
}

func NewViewAssembler(eng engine.DisplayReader, gh ViewGitHub, remote string, visibility Visibility) *ViewAssembler {
	return &ViewAssembler{
		eng:        eng,
		gh:         gh,
		remote:     remote,
		visibility: visibility,
	}
}

func (a *ViewAssembler) Build(ctx context.Context) (httpcontract.ViewResponse, error) {
	snapshot := a.eng.SnapshotForDisplay(ctx, engine.SortStrategySmart)
	view, _ := stackview.ForStacks(snapshot, "")
	stacks := view.WithDetails(ctx, a.eng, a.gh).Stacks()
	details := make([]httpcontract.StackDetail, 0, len(stacks))
	for _, stack := range stacks {
		details = append(details, httpcontract.MapStackDetail(stack))
	}
	recentlyMerged := a.fetchRecentlyMerged(ctx, snapshot)

	return httpcontract.ViewResponse{
		Repo:           a.buildRepo(ctx, snapshot.StackSnapshot),
		Stacks:         details,
		RecentlyMerged: recentlyMerged,
	}, nil
}

func (a *ViewAssembler) buildRepo(ctx context.Context, snapshot *engine.StackSnapshot) httpcontract.RepoResponse {
	owner, repo := "", ""
	var currentUser string
	if a.gh != nil {
		ghRepo := a.gh.Repo()
		owner, repo = ghRepo.Owner, ghRepo.Name
		// currentUser identifies the operator (it comes from the server's
		// GitHub token). On a public read-only server we must not leak that,
		// and we must not spend the operator's GitHub rate limit on
		// anonymous reads — so the lookup is skipped entirely.
		if a.visibility == VisibilityPrivate {
			currentUser, _ = a.gh.GetCurrentUser(ctx)
		}
	}

	return httpcontract.RepoResponse{
		Owner:         owner,
		Repo:          repo,
		Trunk:         snapshot.TrunkName(),
		CurrentBranch: snapshot.CurrentBranch(),
		Remote:        a.remote,
		CurrentUser:   currentUser,
	}
}

func (a *ViewAssembler) fetchRecentlyMerged(ctx context.Context, snapshot engine.DisplaySnapshot) []httpcontract.TrunkCommitResponse {
	recentCommits := a.eng.RecentSnapshotCommits(ctx, snapshot, 10)
	if len(recentCommits) == 0 {
		return nil
	}

	prTitles := a.fetchPRTitles(ctx, recentCommits)
	return httpcontract.MapTrunkCommits(recentCommits, prTitles)
}

// fetchPRTitles collects all unique PR numbers from stack-merge commits and
// batch-fetches their titles from GitHub. Returns nil on error or if no GitHub client.
func (a *ViewAssembler) fetchPRTitles(ctx context.Context, commits []git.RecentCommit) map[git.PRNumber]string {
	if a.gh == nil {
		return nil
	}

	// PR-number collection is shared with the `stackit log` command via internal/git.
	prNumbers := git.RecentCommits(commits).PRTitleNumbers()
	if len(prNumbers) == 0 {
		return nil
	}

	titles, err := a.gh.BatchGetPRTitles(ctx, prNumbers)
	if err != nil {
		return nil
	}
	return titles
}
