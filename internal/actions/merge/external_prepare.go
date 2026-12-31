package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/pr"
)

const (
	incomplete = "incomplete_preparation"
	mismatch   = "head_mismatch"
	changed    = "member_changed"
)

func (e *External) fail(code string, retry bool, err error) error {
	e.Result.Code = code
	e.Result.Retryable = retry
	return err
}

func (e *External) success(state string) {
	e.Result.Code = ""
	e.Result.Retryable = false
	e.Result.State = state
	e.Result.MemberPR = 0
}

func (e *External) verifyMembers(ctx context.Context) error {
	r := &e.Result
	names := make([]string, 1, 1+len(r.Members))
	names[0] = headRef(r.UtilityBranch())
	for _, m := range r.Members {
		names = append(names, headRef(m.Branch))
	}
	refs, err := e.refs(ctx, names...)
	if err != nil {
		return err
	}
	for _, m := range r.Members {
		p, err := e.client.GetPullRequest(ctx, m.PR)
		if err != nil {
			return err
		}
		local, err := e.git.Run(ctx, "rev-parse", "--verify", headRef(m.Branch))
		if err != nil || local != m.SHA || refs[headRef(m.Branch)] != m.SHA || !e.matches(p, m) || p.Draft || p.State != git.PRStateOpen {
			r.MemberPR = m.PR
			return e.fail(changed, false, fmt.Errorf("verify PR #%d is open, ready, in this repository and matches %s -> %s; sync or withdraw and abort the stale candidate", m.PR, m.Branch, m.Base))
		}
	}
	if c := r.Consolidation; c != nil && refs[names[0]] != c.SHA {
		return e.fail(mismatch, false, errors.New("utility branch changed"))
	}
	return nil
}

func (e *External) candidatePR(ctx context.Context, c Candidate) (*github.PullRequestInfo, error) {
	p, err := e.client.GetPullRequest(ctx, c.PR)
	if err != nil {
		return nil, err
	}
	if !e.matches(p, pr.Member{Revision: c.Revision, PR: c.PR, Base: e.Result.Base.Branch}) {
		if p != nil && e.Result.Previous != nil && e.Result.Previous.PR == c.PR {
			e.Result.Previous = &Candidate{Revision: pr.Revision{Branch: p.Head, SHA: p.HeadSHA}, PR: p.Number, URL: p.HTMLURL}
		}
		return nil, e.fail(mismatch, false, errors.New("consolidation PR repository, head or target mismatch"))
	}
	return p, nil
}

// Prepare freezes the plan before confirmation. Execution stops at publication,
// independent of normal ship's wait, method and cleanup settings.
func (e *External) Prepare(ctx context.Context, tip string, dry bool, confirm func(*Plan) error) error {
	return e.prepare(ctx, tip, dry, confirm, nil)
}

func (e *External) prepare(ctx context.Context, tip string, dry bool, confirm func(*Plan) error, old *ExternalResult) error {
	if err := e.start(ctx); err != nil {
		return err
	}
	r := &e.Result
	if old != nil {
		r.Previous = old.Consolidation
		r.PreviousMembers = old.Members
		r.Queue = "unknown"
	}
	plan, v, err := CreateMergePlan(ctx, e.deps.Engine, e.deps.Out, e.client, CreatePlanOptions{Strategy: StrategyShip, TargetBranch: tip, PrepareOnly: true})
	if err != nil {
		return err
	}
	if !v.Valid {
		return FormatValidationError(v.Errors, v.Warnings)
	}
	r.Base.SHA, err = e.trunk(ctx)
	if err != nil {
		return err
	}
	if _, err = e.git.Run(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", headRef(r.Base.Branch), r.Base.SHA); err != nil {
		return fmt.Errorf("local trunk diverges or contains unpushed commits: %w", err)
	}
	parent := r.Base.Branch
	for _, b := range plan.BranchesToMerge {
		sha, err := e.git.Run(ctx, "rev-parse", "--verify", headRef(b.BranchName))
		if err != nil {
			return err
		}
		r.Members = append(r.Members, pr.Member{Revision: pr.Revision{Branch: b.BranchName, SHA: sha}, PR: b.PRNumber, Base: parent})
		parent = b.BranchName
	}
	if _, err = pr.ParsePreparation(r.Trailer()); err != nil {
		return err
	}
	name := r.UtilityBranch()
	if old != nil {
		if err = e.planRefresh(ctx, old); err != nil || r.Action == "reuse" {
			return err
		}
	}
	refs, err := e.refs(ctx, headRef(name))
	if err != nil {
		return err
	}
	s, err := e.snapshot(ctx, r.Preparation)
	if err != nil {
		return err
	}
	utility := git.MetadataRefName(name)
	meta, err := e.metadata(ctx, s.remote[utility])
	if err != nil {
		return err
	}
	existing, err := e.client.GetPullRequestByBranch(ctx, name)
	if err != nil {
		return err
	}
	if sha := refs[headRef(name)]; sha != "" || existing != nil || meta != nil {
		c := &Candidate{Revision: pr.Revision{Branch: name, SHA: sha}}
		r.Consolidation = c
		if existing != nil {
			c.PR = existing.Number
			c.URL = existing.HTMLURL
		}
		info := meta.GetPrInfo()
		if sha == "" || info == nil || meta.GetBranchType() != git.BranchTypeUtility || info.PreparedHead != sha || info.SupersededBy != "" ||
			(info.State != nil && *info.State == git.PRStateClosed) ||
			(info.Number != nil && (existing == nil || *info.Number != existing.Number)) ||
			(existing != nil && (existing.HeadSHA != sha || existing.State != git.PRStateOpen)) {
			return e.fail(mismatch, false, errors.New("previous candidate changed or closed; verify its status before retrying"))
		}
		if err = e.fetch(ctx, headRef(name)); err != nil {
			return err
		}
		original, err := e.readCandidate(ctx, *c)
		if err != nil {
			return e.fail(mismatch, false, err)
		}
		if !slices.Equal(original.Members, r.Members) {
			return e.fail(changed, false, errors.New("previous candidate has different members"))
		}
		if _, err = e.git.Run(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", original.Base.SHA, r.Base.SHA); err != nil {
			return e.fail(mismatch, false, errors.New("captured base is no longer on trunk"))
		}
		if err = e.checkLanding(ctx, *c, r.Base.SHA, true); err != nil {
			return err
		}
		if existing != nil {
			if err = e.checkOpen(ctx, *c); err != nil {
				return err
			}
		}
		if err = e.checkMerge(ctx, r.Base.SHA, c.SHA); err != nil {
			return err
		}
		r.Base = original.Base
		r.Reused = true
	}
	if err = e.verifyMembers(ctx); err != nil {
		return err
	}
	edits, err := e.editLocks(ctx, s, r.Preparation, false)
	if err != nil {
		return e.fail("already_preparing", false, err)
	}
	tree, err := e.mergeTree(ctx, r.Preparation)
	if err != nil {
		return e.fail("merge_conflict", false, err)
	}
	if old != nil {
		if err = e.reserveReplacement(ctx, s, edits); err != nil {
			return err
		}
	}
	if dry {
		e.success("planned")
		return nil
	}
	if err = confirm(plan); err != nil {
		return err
	}
	if err = e.verifyMembers(ctx); err != nil {
		return err
	}
	executor := NewConsolidateMergeExecutor(plan, e.deps.Engine, e.deps)
	var create *Candidate
	if !r.Reused {
		tipSHA := r.Members[len(r.Members)-1].SHA
		msg := executor.commitMessage() + r.Trailer()
		sha, err := e.git.Run(ctx, "commit-tree", tree, "-p", r.Base.SHA, "-p", tipSHA, "-m", msg)
		if err != nil {
			return err
		}
		create = &Candidate{Revision: pr.Revision{Branch: name, SHA: sha}}
		if _, err = e.readCandidate(ctx, *create); err != nil {
			return err
		}
		r.Consolidation = create
		edits.remote[utility] = git.NewMeta().WithBranchType(git.BranchTypeUtility).WithPrInfo(&git.PrInfoPersistence{PreparedHead: sha})
	}
	if old != nil {
		if err = e.verifyPrevious(ctx); err != nil {
			return err
		}
	}
	r.Code = incomplete
	r.Retryable = true
	if err = e.applyLocks(ctx, s, edits, create); err != nil {
		return e.fail(incomplete, true, err)
	}
	c := r.Consolidation
	if err = e.verifyMembers(ctx); err != nil {
		return err
	}
	if existing == nil {
		// Git can report an already identical push as successful for both
		// publishers. Look again before creating and let GitHub arbitrate races.
		existing, err = e.client.GetPullRequestByBranch(ctx, name)
		if err != nil {
			return err
		}
		if existing != nil {
			r.Reused = true
			c.PR = existing.Number
			c.URL = existing.HTMLURL
		}
	}
	if existing == nil {
		existing, err = executor.createConsolidationPR(ctx, name, "An external queue owns landing this consolidation. Do not merge manually.\n\n")
		if err != nil {
			return err
		}
		c.PR = existing.Number
		c.URL = existing.HTMLURL
	}
	if err = e.checkOpen(ctx, *c); err != nil {
		return err
	}
	// Bind the PR number after creation, even if the previous response was lost.
	if create != nil {
		meta = edits.remote[utility]
	}
	info := meta.GetPrInfo()
	if info.Number == nil {
		info.Number = &c.PR
		bound := lockEdits{remote: map[string]*git.Meta{utility: meta.WithPrInfo(info)}}
		if err = e.applyLocks(ctx, s, bound, nil); err != nil {
			return err
		}
	}
	if old != nil {
		if err = e.finishReplacement(ctx, *c); err != nil {
			return err
		}
	}
	e.notify(ctx, *c)
	if err = e.verifyMembers(ctx); err != nil {
		return err
	}
	if err = e.checkOpen(ctx, *c); err != nil {
		return err
	}
	if err = e.verifyPreparationLocks(ctx, *c); err != nil {
		return err
	}
	current, err := e.trunk(ctx)
	if err != nil {
		return err
	}
	if _, err = e.git.Run(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", r.Base.SHA, current); err != nil {
		return e.fail(mismatch, false, errors.New("captured base is no longer on trunk"))
	}
	if err = e.checkLanding(ctx, *c, current, true); err != nil {
		return err
	}
	e.success("prepared")
	return nil
}

func (e *External) verifyPreparationLocks(ctx context.Context, c Candidate) error {
	r := &e.Result
	name := c.Branch
	latest, err := e.snapshot(ctx, r.Preparation)
	if err != nil {
		return err
	}
	boundMeta, err := e.metadata(ctx, latest.remote[git.MetadataRefName(name)])
	if err != nil {
		return err
	}
	boundInfo := boundMeta.GetPrInfo()
	if boundInfo == nil || boundInfo.Number == nil || *boundInfo.Number != c.PR || boundInfo.PreparedHead != c.SHA || boundInfo.State != nil || boundInfo.SupersededBy != "" || boundMeta.GetBranchType() != git.BranchTypeUtility {
		return errors.New("incomplete utility PR metadata")
	}
	for _, m := range r.Members {
		ref := git.MetadataRefName(m.Branch)
		for _, sha := range []string{latest.remote[ref], latest.local[ref]} {
			locked, err := e.metadata(ctx, sha)
			if err != nil {
				return err
			}
			info := locked.GetPrInfo()
			if locked.GetLockReason() != git.LockReasonConsolidating || info == nil || info.MergeBranch == nil || *info.MergeBranch != name || info.Number == nil || *info.Number != m.PR {
				return fmt.Errorf("missing consolidation lock for %s", m.Branch)
			}
		}
	}
	return nil
}

func (e *External) checkOpen(ctx context.Context, c Candidate) error {
	p, err := e.candidatePR(ctx, c)
	if err != nil {
		return err
	}
	if p.State != git.PRStateOpen || p.Draft || p.AutoMerge || c.PR <= 0 || c.URL == "" {
		return e.fail(mismatch, false, errors.New("expected an open, non-draft consolidation PR without automerge"))
	}
	return nil
}

func notice(c Candidate) string {
	return fmt.Sprintf("\n\n> 💡 **Notice**: This PR is part of a stack merge. See PR #%d for details.\n<!-- stackit-external:%s -->", c.PR, c.SHA)
}

func (e *External) notify(ctx context.Context, c Candidate) {
	for _, m := range e.Result.Members {
		p, err := e.client.GetPullRequest(ctx, m.PR)
		if err == nil && e.matches(p, m) && p.State == git.PRStateOpen && !p.Draft && !strings.Contains(p.Body, notice(c)) {
			if old := e.Result.Previous; old != nil {
				p.Body = strings.ReplaceAll(p.Body, notice(*old), "")
			}
			_, err = e.client.UpdatePullRequest(ctx, m.PR, github.UpdatePROptions{Body: new(p.Body + notice(c))})
		}
		if err != nil {
			e.Result.Warnings = append(e.Result.Warnings, fmt.Sprintf("notice on #%d: %v", m.PR, err))
		}
	}
}
