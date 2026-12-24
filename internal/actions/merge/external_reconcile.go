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
	PR      git.PRNumber `json:"pr"`
	Action  string       `json:"action"`
	Message string       `json:"message,omitempty"`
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
	if !strings.HasPrefix(c.Branch, "stack-merge-external-") {
		return errors.New("expected an external consolidation branch")
	}
	if _, err := e.git.Run(ctx, "check-ref-format", headRef(c.Branch)); err != nil {
		return err
	}
	r.Consolidation = &c
	trunk, err := e.trunk(ctx)
	if err != nil {
		return err
	}
	refs, err := e.refs(ctx, headRef(c.Branch))
	if err != nil {
		return err
	}
	if sha := refs[headRef(c.Branch)]; sha != "" {
		if sha != c.SHA {
			return e.fail(mismatch, false, errors.New("utility head changed"))
		}
		if err = e.fetch(ctx, headRef(c.Branch)); err != nil {
			return err
		}
	} else if _, objectErr := e.git.Run(ctx, "cat-file", "-e", c.SHA+"^{commit}"); objectErr != nil && c.PR > 0 {
		if err = e.fetch(ctx, fmt.Sprintf("refs/pull/%d/head", c.PR)); err != nil {
			return err
		}
	}
	p, err := e.readCandidate(ctx, c)
	if err != nil {
		return e.fail(mismatch, false, err)
	}
	r.Preparation = p
	for _, m := range p.Members {
		if m.PR == c.PR {
			return errors.New("consolidation cannot be its own member")
		}
	}
	if err = e.checkLanding(ctx, c, trunk, abort); err != nil {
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
	cleaner := NewPRCleaner(e.deps, e.deps.Engine, PRCleanupConfig{Source: CleanupSourceConsolidate, ConsolidationPRNumber: c.PR})
	var failures []error
	for _, m := range p.Members {
		result := MemberResult{PR: m.PR}
		result.Action, err = e.reconcileMember(ctx, c, m, abort, cleaner.buildFooter())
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

func (e *External) reconcileMember(ctx context.Context, c Candidate, m pr.Member, abort bool, footer string) (string, error) {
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
		if p.State == git.PRStateMerged {
			return "already_merged", nil
		}
		if p.State == git.PRStateClosed {
			return "already_closed", nil
		}
		if p.State != git.PRStateOpen || p.Draft || !e.matches(p, m) {
			return "preserved_changed", nil
		}
		body := strings.ReplaceAll(p.Body, notice(c), "")
		if !abort && !strings.Contains(body, footer) {
			body += footer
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
		if abort {
			return "preserved", nil
		}
		return "closed", e.client.ClosePullRequest(ctx, m.PR)
	}
	return "", errors.New("unable to reconcile member")
}
