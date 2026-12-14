package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/xslices"
)

const pullRequestInfoFields = "number title body state url isDraft baseRefName headRefName"

// batchGetPRInfoByBranchGraphQL fetches the most recent pull request associated
// (as head ref) with each branch in a single GraphQL query, replacing one REST
// list call per branch. Branches with no associated PR are absent from the
// returned map.
func batchGetPRInfoByBranchGraphQL(ctx context.Context, runner GitCommandRunner, repo Repo, branchNames []string) (map[string]*PullRequestInfo, error) {
	results := make(map[string]*PullRequestInfo, len(branchNames))
	if len(branchNames) == 0 {
		return results, nil
	}

	// Deduplicate while keeping a stable order for alias assignment.
	unique := xslices.Unique(branchNames)

	query, variables := buildPRInfoByBranchQuery(repo, unique)
	body, err := executeGraphQLQuery(ctx, runner, query, variables)
	if err != nil {
		return nil, err
	}
	return parsePRInfoByBranchResponse(body, unique)
}

// buildPRInfoByBranchQuery builds a GraphQL query that resolves each branch's
// head PR under a b<index> alias. Branch names are passed as variables so names
// containing slashes or other characters need no escaping.
func buildPRInfoByBranchQuery(repo Repo, branches []string) (string, map[string]any) {
	var b strings.Builder
	b.WriteString("query($owner: String!, $repo: String!")
	for i := range branches {
		fmt.Fprintf(&b, ", $b%d: String!", i)
	}
	b.WriteString(") {\n")
	b.WriteString("  repository(owner: $owner, name: $repo) {\n")
	for i := range branches {
		fmt.Fprintf(&b, "    b%d: ref(qualifiedName: $b%d) {\n", i, i)
		// GitHub does not honor orderBy on associatedPullRequests, so asking
		// for a single node returns an arbitrary one — in practice the oldest,
		// which is a closed PR whenever a branch has been resubmitted. Fetch
		// the set and choose in selectPullRequestInfo instead.
		fmt.Fprintf(&b, "      associatedPullRequests(first: %d) {\n", associatedPRFetchLimit)
		b.WriteString("        nodes { " + pullRequestInfoFields + " }\n")
		b.WriteString("      }\n")
		b.WriteString("    }\n")
	}
	b.WriteString("  }\n")
	b.WriteString("}\n")

	variables := map[string]any{
		graphqlVarOwner: repo.Owner,
		graphqlVarRepo:  repo.Name,
	}
	for i, name := range branches {
		variables[fmt.Sprintf("b%d", i)] = git.BranchRefName(name)
	}
	return b.String(), variables
}

// supplementPRInfoByNumberGraphQL resolves PRs for branches whose head refs
// are no longer present. A missing ref is not itself a deletion signal: only a
// previously recorded PR number is eligible for this supplemental lookup.
func supplementPRInfoByNumberGraphQL(ctx context.Context, runner GitCommandRunner, repo Repo, infos map[string]*PullRequestInfo, knownPRNumbers map[string]git.PRNumber) error {
	if len(knownPRNumbers) == 0 {
		return nil
	}

	prNumbers := make([]git.PRNumber, 0, len(knownPRNumbers))
	for branchName, number := range knownPRNumbers {
		if number > 0 && infos[branchName] == nil {
			prNumbers = append(prNumbers, number)
		}
	}
	byNumber, err := fetchPRsByNumber(ctx, runner, repo, prNumbers, pullRequestInfoFields, parsePRInfoByNumberResponse)
	if err != nil {
		return err
	}
	addPRInfoForKnownBranches(infos, knownPRNumbers, byNumber)
	return nil
}

func parsePRInfoByNumberResponse(body []byte, prNumbers []git.PRNumber) (map[git.PRNumber]*PullRequestInfo, error) {
	return parsePRNumberQueryResponse(body, prNumbers, func(node *pullRequestNode) (*PullRequestInfo, bool) {
		return node.info(), true
	})
}

func addPRInfoForKnownBranches(infos map[string]*PullRequestInfo, knownPRNumbers map[string]git.PRNumber, byNumber map[git.PRNumber]*PullRequestInfo) {
	for branchName, number := range knownPRNumbers {
		if infos[branchName] != nil {
			continue
		}
		if info := byNumber[number]; info != nil {
			infos[branchName] = info
		}
	}
}

// parsePRInfoByBranchResponse maps each b<index> alias back to its branch name.
// A missing ref or a ref with no associated PR is skipped (left out of the map),
// matching the prior per-branch behavior where such branches kept their existing
// local PR info.
func parsePRInfoByBranchResponse(body []byte, branches []string) (map[string]*PullRequestInfo, error) {
	repo, err := parseRepository(body)
	if err != nil {
		return nil, err
	}
	type ref struct{ AssociatedPullRequests connection[*pullRequestNode] }
	results := make(map[string]*PullRequestInfo, len(branches))
	for i, name := range branches {
		branch := decodeAlias[ref](repo, fmt.Sprintf("b%d", i))
		if branch == nil {
			continue
		}
		nodes := branch.AssociatedPullRequests.Nodes
		infos := make([]*PullRequestInfo, 0, len(nodes))
		for _, node := range nodes {
			if node != nil {
				infos = append(infos, node.info())
			}
		}
		if selected := selectPullRequestInfo(infos); selected != nil {
			results[name] = selected
		}
	}
	return results, nil
}

// associatedPRFetchLimit caps how many of a branch's associated PRs are
// examined. A branch accumulates one per submission cycle; ten covers any
// realistic history without paging.
const associatedPRFetchLimit = 10

// selectPullRequestInfo picks the PR that represents a branch's current state.
//
// A branch can have several associated PRs — closing one and opening another
// for the same head leaves both attached forever. An OPEN PR is always the
// live one; failing that a MERGED PR describes what happened to the branch,
// and only then does a CLOSED PR apply. Within a state the highest number is
// the most recent.
//
// Getting this wrong is not cosmetic: adopting a stale CLOSED PR makes submit
// try to create a PR that already exists, and makes sync treat a live branch
// as landed work to delete.
func selectPullRequestInfo(infos []*PullRequestInfo) *PullRequestInfo {
	rank := func(state git.PRState) int {
		switch state {
		case git.PRStateOpen:
			return 3
		case git.PRStateMerged:
			return 2
		default:
			return 1
		}
	}

	var best *PullRequestInfo
	for _, info := range infos {
		if info == nil {
			continue
		}
		switch {
		case best == nil:
		case rank(info.State) > rank(best.State):
		case rank(info.State) == rank(best.State) && info.Number > best.Number:
		default:
			continue
		}
		best = info
	}
	return best
}

type pullRequestNode struct {
	Number                   git.PRNumber
	Title, Body, State, URL  string
	IsDraft                  bool
	BaseRefName, HeadRefName string
}

func (n *pullRequestNode) info() *PullRequestInfo {
	return &PullRequestInfo{
		Number:  n.Number,
		Title:   n.Title,
		Body:    n.Body,
		State:   git.PRState(strings.ToUpper(n.State)),
		HTMLURL: n.URL,
		Draft:   n.IsDraft,
		Base:    n.BaseRefName,
		Head:    n.HeadRefName,
	}
}
