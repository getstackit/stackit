package httpcontract

import (
	"strings"
	"time"
	"unicode"

	"github.com/getstackit/stackit/internal/actions/stackview"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// MapBranch combines a captured branch with Git and forge data from this request.
func MapBranch(branch stackview.Branch) BranchResponse {
	remoteStatus, stat, commits, commitInfo := branch.Remote, branch.Stat, branch.Commits, branch.Info
	resp := BranchResponse{
		Name:         branch.Name,
		Parent:       branch.Parent,
		Depth:        branch.Depth,
		IsCurrent:    branch.IsCurrent,
		NeedsRestack: branch.NeedsRestack,
		IsLocked:     branch.LockReason.IsLocked(),
		LockReason:   string(branch.LockReason),
		IsFrozen:     branch.Frozen,
		Children:     branch.Children,
		Scope:        branch.Scope.String(),
	}

	resp.Revision = stat.ShortSHA
	resp.CommitCount = stat.CommitCount
	resp.LinesAdded = stat.LinesAdded
	resp.LinesDeleted = stat.LinesDeleted

	if !commitInfo.Date.IsZero() {
		resp.CommitDate = commitInfo.Date.Format(time.RFC3339)
	}
	resp.CommitAuthor = commitInfo.Author

	// Map commits
	if len(commits) > 0 {
		resp.Commits = mapCommits(commits)
	}

	// Map PR info
	if prInfo := branch.PRInfo(); prInfo != nil && prInfo.Number() != nil {
		resp.PR = mapPR(prInfo)
	}

	// Map CI checks
	if branch.Checks != nil {
		resp.CI = mapCI(branch.Checks)
	}

	// Map remote status
	resp.RemoteStatus = &RemoteStatus{
		Ahead:         remoteStatus.Ahead(),
		Behind:        remoteStatus.Behind(),
		Diverged:      remoteStatus.Diverged(),
		MissingRemote: remoteStatus.MissingRemote(),
	}

	return resp
}

// MapStackSummary uses the same local facts as the per-branch responses.
func MapStackSummary(stack stackview.Stack) StackSummary {
	root := stack.Root()
	desc := stack.Description()
	return StackSummary{
		RootBranch:  root.Name,
		Title:       desc.Title,
		Status:      string(stack.LocalStatus()),
		Scope:       root.Scope.String(),
		BranchCount: stack.DisplayCount(),
		PRCount:     stack.PRCount(),
		IsCurrent:   stack.IsCurrent(),
		HasWorktree: root.IsWorktreeAnchor(),
		Description: desc.Description,
		Owner:       stack.Owner(),
	}
}

// MapStackDetail combines the stack's display order with batched Git and forge data.
func MapStackDetail(stack stackview.Stack) StackDetail {
	summary := MapStackSummary(stack)
	branches := make([]BranchResponse, 0, summary.BranchCount)
	for branch := range stack.Branches() {
		branches = append(branches, MapBranch(branch))
	}
	return StackDetail{StackSummary: summary, Branches: branches}
}

func mapPR(prInfo *engine.PrInfo) *PRResponse {
	pr := &PRResponse{
		Title:   prInfo.Title(),
		State:   string(prInfo.State()),
		URL:     prInfo.URL(),
		IsDraft: prInfo.IsDraft(),
		Base:    prInfo.Base(),
	}
	if prInfo.Number() != nil {
		pr.Number = int(*prInfo.Number())
	}
	return pr
}

func mapCI(checks *github.CheckStatus) *CIResponse {
	ci := &CIResponse{
		ReviewDecision: string(checks.ReviewDecision),
	}

	switch {
	case checks.Passing:
		ci.Status = "passing"
	case checks.Pending:
		ci.Status = "pending"
	case len(checks.Checks) > 0:
		ci.Status = "failing"
	default:
		ci.Status = "none"
	}

	ci.Checks = make([]CheckDetailResponse, len(checks.Checks))
	for i, check := range checks.Checks {
		ci.Checks[i] = CheckDetailResponse{
			Name:       check.Name,
			Status:     string(check.Status),
			Conclusion: string(check.Conclusion),
		}
	}

	return ci
}

func mapCommits(records git.Commits) []CommitResponse {
	commits := make([]CommitResponse, 0, len(records))
	for _, commit := range records {
		date, err := time.Parse(time.RFC3339, commit.AuthorDate)
		if err != nil {
			continue
		}
		commits = append(commits, CommitResponse{
			SHA: commit.ShortSHA, Message: strings.TrimRightFunc(commit.Subject, unicode.IsSpace), Date: date.UTC().Format(time.RFC3339),
		})
	}
	return commits
}

// MapTrunkCommits converts git RecentCommit values to API TrunkCommitResponse values.
// Commits whose PR number is already represented by a stack-merge's StackPRs are
// filtered out so that consolidated stacks don't show duplicate entries.
// prTitles is an optional map of PR number to title; pass nil if unavailable.
func MapTrunkCommits(commits []git.RecentCommit, prTitles map[git.PRNumber]string) []TrunkCommitResponse {
	// Drop constituent-PR commits already represented by a stack-merge. The
	// collapse logic is shared with the `stackit log` command via internal/git.
	collapsed := git.RecentCommits(commits).Collapse()

	result := make([]TrunkCommitResponse, 0, len(collapsed))
	for _, c := range collapsed {
		// Message substitution and constituent-title selection are shared with
		// the `stackit log` command via internal/git.
		resp := TrunkCommitResponse{
			SHA:           git.ShortRevision(c.SHA, 0),
			Message:       c.DisplayMessage(prTitles),
			Author:        c.Author,
			Date:          c.Date.Format(time.RFC3339),
			PRNumber:      int(c.PRNumber),
			Kind:          string(c.Kind),
			StackSize:     c.StackSize,
			StackPRs:      prNumbersToInts(c.StackPRNumbers),
			StackScope:    c.StackScope,
			StackPRTitles: prTitlesToInts(c.ConstituentPRTitles(prTitles)),
		}

		if resp.Kind == "" {
			resp.Kind = TrunkCommitKindRegular
			if c.StackSize > 0 {
				resp.Kind = TrunkCommitKindStackMerge
			}
		}

		result = append(result, resp)
	}
	return result
}

// prNumbersToInts converts typed PR numbers to the plain ints the API contract
// carries, returning nil for an empty list (as append onto a nil slice did).
func prNumbersToInts(numbers []git.PRNumber) []int {
	if len(numbers) == 0 {
		return nil
	}
	ints := make([]int, len(numbers))
	for i, n := range numbers {
		ints[i] = int(n)
	}
	return ints
}

// prTitlesToInts re-keys a PR-number → title map by plain int for the API
// contract, preserving nil.
func prTitlesToInts(titles map[git.PRNumber]string) map[int]string {
	if titles == nil {
		return nil
	}
	out := make(map[int]string, len(titles))
	for n, title := range titles {
		out[int(n)] = title
	}
	return out
}
