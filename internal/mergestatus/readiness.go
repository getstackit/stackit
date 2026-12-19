// Package mergestatus describes which PRs can merge next. It does not
// authorize merges or replace the shipping wizard's local preflight.
package mergestatus

import (
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

type State string

const (
	Ready       State = "ready"
	Waiting     State = "waiting_on_parent"
	Blocked     State = "blocked"
	Review      State = "review_required"
	Running     State = "running"
	Draft       State = "draft"
	Unknown     State = "unknown"
	Unpublished State = "unpublished"
)

// Entry records current readiness separately from the parent dependency.
type Entry struct {
	LocalBase      string                `json:"local_base,omitempty"`
	ReviewDecision github.ReviewDecision `json:"review_decision,omitempty"`
	ChecksUnknown  bool                  `json:"checks_unknown,omitempty"`
	Number         git.PRNumber          `json:"number,omitempty"`
	Branch         string                `json:"branch"`
	Base           string                `json:"base"`
	Title          string                `json:"title,omitempty"`
	Author         string                `json:"author,omitempty"`
	URL            string                `json:"url,omitempty"`
	Parent         git.PRNumber          `json:"parent_pr,omitempty"`
	State          State                 `json:"status"`
	Reason         string                `json:"reason,omitempty"`
	Failed         []string              `json:"failed_checks,omitempty"`
	Pending        []string              `json:"pending_checks,omitempty"`
	Threads        int                   `json:"unresolved_threads"`
	MoreThreads    bool                  `json:"more_threads,omitempty"`
	Fork           bool                  `json:"fork,omitempty"`
	Local          bool                  `json:"local"`
	Diverged       bool                  `json:"local_differs,omitempty"`
	Depth          int                   `json:"depth"`
}

func assess(p github.OpenPR, parent git.PRNumber) Entry {
	checks := p.Checks(parent != 0)
	e := Entry{ReviewDecision: p.ReviewDecision, ChecksUnknown: checks.Unknown, Number: p.Number, Branch: p.HeadRefName, Base: p.BaseRefName, Title: p.Title, Author: p.Author.Login, URL: p.URL, Parent: parent,
		Fork: p.IsCrossRepository, Failed: checks.Failed, Pending: checks.Running, MoreThreads: p.ReviewThreads.PageInfo.HasNextPage}
	for _, thread := range p.ReviewThreads.Nodes {
		if !thread.IsResolved {
			e.Threads++
		}
	}
	switch {
	case p.IsDraft:
		e.State, e.Reason = Draft, "draft"
	case p.Mergeable == "CONFLICTING" || p.MergeStateStatus == "DIRTY":
		e.State, e.Reason = Blocked, "conflicts"
	case p.ReviewDecision == github.ReviewDecisionChangesRequested:
		e.State, e.Reason = Blocked, "changes_requested"
	case len(e.Failed) > 0:
		e.State, e.Reason = Blocked, "ci_failing"
	case p.ReviewDecision == github.ReviewDecisionReviewRequired:
		e.State, e.Reason = Review, "review_required"
	case len(e.Pending) > 0:
		e.State, e.Reason = Running, "ci_pending"
	case checks.Unknown || p.Mergeable != "MERGEABLE" || p.MergeStateStatus == "UNKNOWN" || p.MergeStateStatus == "":
		e.State, e.Reason = Unknown, string(Unknown)
	case p.MergeStateStatus == "BEHIND":
		e.State, e.Reason = Blocked, "behind_base"
	case parent != 0:
		e.State = Waiting
	case p.MergeStateStatus == "CLEAN" || p.MergeStateStatus == "HAS_HOOKS":
		e.State = Ready
	default:
		e.State, e.Reason = Blocked, "github_blocked"
	}
	return e
}
