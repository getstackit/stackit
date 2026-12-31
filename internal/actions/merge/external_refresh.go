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

// Refresh keeps the v1 identity intact or publishes a new selection under
// its own utility ref. Withdrawal is an operator attestation for the pinned
// PR and head. No local state can establish that the queue is inactive.
func (e *External) Refresh(ctx context.Context, c Candidate, dry, withdrawn bool) error {
	if c.PR <= 0 || !pr.FullOID(c.SHA) {
		return errors.New("expected a PR and prepared head")
	}
	if err := e.Inspect(ctx, c); err != nil {
		return err
	}
	old := e.Result
	switch old.State {
	case externalLanded, "merged_without_ancestry":
		return e.fail("already_landed", false, errors.New("check landing evidence and run merge finalize"))
	case "unlanded", "superseded":
	default:
		return e.fail(mismatch, false, errors.New("preparation has been aborted"))
	}
	return e.prepare(ctx, old.Members[len(old.Members)-1].Branch, dry, func(*Plan) error {
		if !withdrawn {
			return e.fail("withdrawal_required", false, fmt.Errorf("withdraw or verify no active request for #%d at %s, then pass --withdrawn", c.PR, c.SHA))
		}
		return nil
	}, &old)
}

func (e *External) planRefresh(ctx context.Context, old *ExternalResult) error {
	r := &e.Result
	if len(r.Members) != len(old.Members) {
		return e.fail(changed, false, errors.New("refresh requires the original ordered member PRs"))
	}
	for i, m := range r.Members {
		prev := old.Members[i]
		prev.SHA = m.SHA
		if prev != m {
			return e.fail(changed, false, fmt.Errorf("member identity or base changed at #%d", m.PR))
		}
	}
	if old.Successor == "" {
		if err := e.checkOpen(ctx, *old.Consolidation); err != nil {
			return err
		}
	}
	if _, err := e.git.Run(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", old.Base.SHA, r.Base.SHA); err != nil {
		return e.fail(mismatch, false, errors.New("captured base is no longer on trunk"))
	}
	if old.Successor != "" && old.Successor != r.UtilityBranch() {
		return e.fail(mismatch, false, fmt.Errorf("already superseded by %s", old.Successor))
	}
	if r.UtilityBranch() != old.Consolidation.Branch {
		r.Action = "replace"
		return e.checkMerge(ctx, r.Base.SHA, r.Members[len(r.Members)-1].SHA)
	}
	r.Action = "reuse"
	r.Consolidation = old.Consolidation
	if err := e.verifyMembers(ctx); err != nil {
		return err
	}
	if err := e.verifyPrevious(ctx); err != nil {
		return err
	}
	if err := e.verifyPreparationLocks(ctx, *r.Consolidation); err != nil {
		return e.fail(mismatch, false, err)
	}
	r.Base = old.Base
	r.Reused = true
	e.success("prepared")
	return nil
}

func (e *External) checkMerge(ctx context.Context, trunk, head string) error {
	_, err := e.git.Run(ctx, "--no-replace-objects", "merge-tree", "--write-tree", "--name-only", "-z", trunk, head)
	if err == nil {
		return nil
	}
	cmd, ok := errors.AsType[*git.CommandError](err)
	if !ok || cmd.Stdout == "" {
		return err
	}
	paths, _, _ := strings.Cut(cmd.Stdout, "\x00\x00")
	_, paths, _ = strings.Cut(paths, "\x00")
	e.Result.Conflicts = strings.Split(paths, "\x00")
	// Attribute paths to the member deltas, including changes brought in
	// by a merge. A path can be touched by more than one PR.
	base := e.Result.Base.SHA
	for _, m := range e.Result.Members {
		args := []string{"--no-replace-objects", "--literal-pathspecs", "diff", "--name-only", "-z", base + "..." + m.SHA, "--"}
		if out, diffErr := e.git.Run(ctx, append(args, e.Result.Conflicts...)...); diffErr == nil && out != "" {
			e.Result.Results = append(e.Result.Results, MemberResult{PR: m.PR, Action: "conflict", Message: strings.ReplaceAll(strings.TrimSuffix(out, "\x00"), "\x00", ", ")})
		}
		base = m.SHA
	}
	return e.fail("merge_conflict", false, fmt.Errorf("conflicts in %s. Withdraw the exact queue request, repair and submit the stack, then refresh", strings.Join(e.Result.Conflicts, ", ")))
}

func (e *External) verifyPrevious(ctx context.Context) error {
	r := &e.Result
	old := *r.Previous
	p, err := e.candidatePR(ctx, old)
	if err != nil {
		return err
	}
	if p.Draft || p.AutoMerge || p.State != git.PRStateOpen && (!r.Reused || p.State != git.PRStateClosed) {
		return e.fail(mismatch, false, errors.New("previous PR is no longer eligible for refresh"))
	}
	refs, err := e.refs(ctx, headRef(old.Branch))
	if err != nil {
		return err
	}
	r.UtilityHead = refs[headRef(old.Branch)]
	if r.UtilityHead != old.SHA {
		return e.fail(mismatch, false, errors.New("previous utility head changed"))
	}
	trunk, err := e.trunk(ctx)
	if err != nil {
		return err
	}
	r.TrunkHead = trunk
	if err = e.checkLanding(ctx, old, trunk, true); err != nil {
		return err
	}
	if _, err = e.git.Run(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", r.Base.SHA, trunk); err != nil {
		return e.fail(mismatch, false, errors.New("base no longer on trunk"))
	}
	return e.checkMerge(ctx, trunk, r.Consolidation.SHA)
}

// Lease the predecessor marker in the same atomic push as the new head
// and member locks. A retry may only resume that same successor.
func (e *External) reserveReplacement(ctx context.Context, s lockSnapshot, edits lockEdits) error {
	r := &e.Result
	old := r.Previous
	ref := git.MetadataRefName(old.Branch)
	refs, err := e.refs(ctx, ref)
	if err != nil {
		return err
	}
	s.remote[ref] = refs[ref]
	if err = e.fetch(ctx, ref); err != nil {
		return err
	}
	meta, err := e.metadata(ctx, refs[ref])
	if err != nil {
		return err
	}
	info := meta.GetPrInfo()
	if info == nil || info.Number == nil || *info.Number != old.PR || info.PreparedHead != old.SHA || info.State != nil || meta.GetBranchType() != git.BranchTypeUtility {
		return e.fail(mismatch, false, errors.New("missing or stale predecessor marker"))
	}
	if info.SupersededBy != "" && info.SupersededBy != r.UtilityBranch() || r.Reused != (info.SupersededBy != "") {
		return e.fail(mismatch, false, fmt.Errorf("replacement changed, inspect #%d", old.PR))
	}
	info.SupersededBy = r.UtilityBranch()
	edits.remote[ref] = meta.WithPrInfo(info)
	return nil
}

func (e *External) finishReplacement(ctx context.Context, c Candidate) error {
	old := *e.Result.Previous
	if err := e.verifyPrevious(ctx); err != nil {
		return err
	}
	for _, link := range []struct {
		from, to Candidate
		relation string
	}{{c, old, "Replaces"}, {old, c, "Superseded by"}} {
		p, err := e.candidatePR(ctx, link.from)
		if err != nil {
			return err
		}
		line := fmt.Sprintf("\n\n%s #%d at `%s`.", link.relation, link.to.PR, link.to.SHA)
		if !strings.Contains(p.Body, line) {
			if _, err = e.client.UpdatePullRequest(ctx, p.Number, github.UpdatePROptions{Body: new(p.Body + line)}); err != nil {
				return err
			}
		}
	}
	return e.abortCandidate(ctx, old)
}
