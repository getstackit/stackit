package merge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/pr"
)

// MemberResult records independent reconciliation outcomes for callers.
type MemberResult struct {
	PR         git.PRNumber `json:"pr"`
	RemoteHead string       `json:"remote_head,omitempty"`
	Locked     bool         `json:"locked,omitempty"`
	Action     string       `json:"action"`
	Message    string       `json:"message,omitempty"`
}

// Reconcile verifies the caller's expected revision against the forge and
// remote trunk. A branch without a PR is accepted only for interrupted aborts.
func (e *External) Reconcile(ctx context.Context, c Candidate, abort bool, confirm func(Candidate) error) error {
	if err := e.start(ctx); err != nil {
		return err
	}
	r := &e.Result
	if !pr.FullOID(c.SHA) {
		return e.fail(mismatch, false, errors.New("pass the full prepared commit via --head"))
	}
	if c.PR > 0 && c.Branch == "" {
		p, err := e.client.GetPullRequest(ctx, c.PR)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("unknown consolidation PR")
		}
		c.Branch, c.URL = p.Head, p.HTMLURL
		if _, err = e.candidatePR(ctx, c); err != nil {
			return err
		}
	} else if !abort || c.PR != 0 || c.Branch == "" {
		return errors.New("provide --pr, or --branch alone to abort before PR creation")
	}
	if err := e.loadCandidate(ctx, c); err != nil {
		return err
	}
	p := r.Preparation
	if err := e.checkLanding(ctx, c, r.TrunkHead, abort); err != nil {
		return err
	}
	s, err := e.snapshot(ctx, p)
	if err != nil {
		return err
	}
	ref := git.MetadataRefName(c.Branch)
	meta, err := e.metadata(ctx, s.remote[ref])
	if err != nil {
		return err
	}
	info := meta.GetPrInfo()
	if meta != nil && (info == nil || info.PreparedHead != c.SHA || meta.GetBranchType() != git.BranchTypeUtility || (info.Number != nil && *info.Number != c.PR)) {
		return e.fail(mismatch, false, errors.New("conflicting utility metadata"))
	}
	if c.PR == 0 && meta == nil {
		return errors.New("missing branch-only preparation marker")
	}
	edits, err := e.editLocks(ctx, s, p, true)
	if err != nil {
		return err
	}
	if err = confirm(c); err != nil {
		return err
	}
	if c.PR > 0 {
		if _, err = e.candidatePR(ctx, c); err != nil {
			return err
		}
	}
	r.Code = "cleanup_incomplete"
	r.Retryable = true
	if abort {
		if err = e.abortCandidate(ctx, c); err != nil {
			return err
		}
		if info != nil {
			info.State = new(git.PRStateClosed)
			edits.remote[ref] = meta.WithPrInfo(info)
		}
	}

	var failures []error
	for _, m := range p.Members {
		result := MemberResult{PR: m.PR}
		result.Action, err = e.reconcileMember(ctx, c, m, abort)
		if err != nil {
			result.Action = "failed"
			result.Message = err.Error()
			failures = append(failures, fmt.Errorf("PR #%d: %w", m.PR, err))
		}
		r.Results = append(r.Results, result)
	}
	if err = e.applyLocks(ctx, s, edits, nil); err != nil {
		failures = append(failures, err)
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	if abort {
		e.success("aborted")
	} else {
		e.success("finalized")
	}
	return nil
}

func (e *External) checkLanding(ctx context.Context, c Candidate, trunk string, abort bool) error {
	// Avoid treating a missing object or a shallow boundary as proof of absence.
	base, err := e.git.Run(ctx, "--no-replace-objects", "merge-base", c.SHA, trunk)
	if err != nil {
		return err
	}
	if abort && base == c.SHA {
		return e.fail("already_landed", false, errors.New("candidate already landed; use merge finalize"))
	}
	if !abort && base != c.SHA {
		return e.fail("not_landed", true, errors.New("exact prepared commit is not on remote trunk"))
	}
	return nil
}

func (e *External) abortCandidate(ctx context.Context, c Candidate) error {
	trunk, err := e.trunk(ctx)
	if err != nil {
		return err
	}
	if err = e.checkLanding(ctx, c, trunk, true); err != nil {
		return err
	}
	if c.PR == 0 {
		existing, err := e.client.GetPullRequestByBranch(ctx, c.Branch)
		if err != nil {
			return err
		}
		if existing != nil {
			return fmt.Errorf("use --pr %d to abort this consolidation", existing.Number)
		}
		return nil
	}
	p, err := e.candidatePR(ctx, c)
	if err != nil {
		return err
	}
	switch p.State {
	case git.PRStateMerged:
		return e.fail("already_landed", false, errors.New("GitHub reports this candidate merged"))
	case git.PRStateClosed:
		return nil
	case git.PRStateOpen:
		return e.client.ClosePullRequest(ctx, c.PR)
	default:
		return errors.New("unknown consolidation state")
	}
}

func (e *External) reconcileMember(ctx context.Context, c Candidate, m pr.Member, abort bool) (string, error) {
	if c.PR == 0 {
		return "preserved", nil
	}
	for pass := 0; pass < 2; pass++ {
		p, err := e.client.GetPullRequest(ctx, m.PR)
		if err != nil {
			return "", err
		}
		if p == nil {
			return "", errors.New("missing member PR")
		}
		if p.Draft || !e.matches(p, m) {
			return "preserved_changed", nil
		}
		if p.State != git.PRStateOpen && p.State != git.PRStateClosed && p.State != git.PRStateMerged {
			return "preserved_changed", nil
		}
		body := strings.ReplaceAll(p.Body, notice(c), "")
		// readCandidate verified the ordered member ancestry, and
		// checkLanding proved that the exact prepared commit is on trunk.
		if !abort {
			banner := fmt.Sprintf("> **Landed through #%d** in [%s](https://github.com/%s/commit/%s). This PR's pinned head `%s` is included on `%s`.\n\n", c.PR, c.SHA[:8], e.repo, c.SHA, m.SHA, e.Result.Base.Branch)
			if !strings.Contains(body, banner) {
				body = banner + body
			}
		}
		if body != p.Body {
			if pass > 0 {
				return "", errors.New("could not verify updated PR body")
			}
			if _, err = e.client.UpdatePullRequest(ctx, m.PR, github.UpdatePROptions{Body: &body}); err != nil {
				return "", err
			}
			continue
		}
		if p.State == git.PRStateMerged {
			return "already_merged", nil
		}
		if p.State == git.PRStateClosed {
			return "already_closed", nil
		}
		if abort {
			return "preserved", nil
		}
		return "closed", e.client.ClosePullRequest(ctx, m.PR)
	}
	return "", errors.New("unable to reconcile member")
}
