package merge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/pr"
)

const externalLanded = "landed"

func (e *External) loadCandidate(ctx context.Context, c Candidate) error {
	r := &e.Result
	if !pr.FullOID(c.SHA) {
		return errors.New("missing or invalid prepared head")
	}
	if !strings.HasPrefix(c.Branch, "stack-merge-external-") {
		return errors.New("expected an external consolidation branch")
	}
	if _, err := e.git.Run(ctx, "check-ref-format", headRef(c.Branch)); err != nil {
		return err
	}
	r.Consolidation = &c
	trunk, err := e.trunk(ctx)
	r.TrunkHead = trunk
	if err != nil {
		return err
	}
	refs, err := e.refs(ctx, headRef(c.Branch))
	if err != nil {
		return err
	}
	r.UtilityHead = refs[headRef(c.Branch)]
	if sha := r.UtilityHead; sha != "" {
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

	return nil
}

// Inspect resolves a utility PR, utility branch or locked member using remote
// state alone. The external queue cannot be inferred from GitHub PR state.
func (e *External) Inspect(ctx context.Context, c Candidate) error {
	if err := e.start(ctx); err != nil {
		return err
	}
	r := &e.Result
	r.Queue = "unknown"
	if c.PR == 0 {
		if _, err := e.git.Run(ctx, "check-ref-format", headRef(c.Branch)); err != nil {
			return err
		}
		if !strings.HasPrefix(c.Branch, "stack-merge-external-") {
			ref := git.MetadataRefName(c.Branch)
			refs, err := e.refs(ctx, ref)
			if err != nil {
				return err
			}
			if refs[ref] == "" {
				return errors.New("no remote preparation for member")
			}
			if err = e.fetch(ctx, ref); err != nil {
				return err
			}
			meta, err := e.metadata(ctx, refs[ref])
			if err != nil {
				return err
			}
			info := meta.GetPrInfo()
			if info == nil || info.MergeBranch == nil {
				return errors.New("no active preparation for member")
			}
			c.Branch = *info.MergeBranch
		}
		if !strings.HasPrefix(c.Branch, "stack-merge-external-") {
			return errors.New("expected external utility branch")
		}
		p, err := e.client.GetPullRequestByBranch(ctx, c.Branch)
		if err != nil {
			return err
		}
		if p != nil {
			c.PR = p.Number
		} else {
			refs, err := e.refs(ctx, headRef(c.Branch))
			if err != nil {
				return err
			}
			c.SHA = refs[headRef(c.Branch)]
		}
	}
	if c.PR > 0 {
		p, err := e.client.GetPullRequest(ctx, c.PR)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("unknown consolidation PR")
		}
		if c.Branch == "" {
			c.Branch = p.Head
		}
		c.URL = p.HTMLURL
		r.Consolidation = &Candidate{Revision: pr.Revision{Branch: p.Head, SHA: p.HeadSHA}, PR: p.Number, URL: p.HTMLURL}
		if c.SHA == "" {
			c.SHA = p.HeadSHA
		}
		if !e.matches(p, pr.Member{Revision: c.Revision, PR: c.PR, Base: r.Base.Branch}) {
			return e.fail(mismatch, false, errors.New("consolidation PR repository, head or target mismatch"))
		}
		r.PRState = string(p.State)
	}
	if err := e.loadCandidate(ctx, c); err != nil {
		return err
	}
	base, err := e.git.Run(ctx, "--no-replace-objects", "merge-base", c.SHA, r.TrunkHead)
	if err != nil {
		return err
	}
	s, err := e.snapshot(ctx, r.Preparation)
	if err != nil {
		return err
	}
	meta, err := e.metadata(ctx, s.remote[git.MetadataRefName(c.Branch)])
	if err != nil {
		return err
	}
	info := meta.GetPrInfo()
	if (meta != nil || c.PR == 0) && (info == nil || meta.GetBranchType() != git.BranchTypeUtility || info.PreparedHead != c.SHA || info.Number != nil && *info.Number != c.PR) {
		return e.fail(mismatch, false, errors.New("conflicting utility metadata"))
	}
	if info != nil {
		r.Successor = info.SupersededBy
		if r.Successor != "" {
			digest, ok := strings.CutPrefix(r.Successor, "stack-merge-external-")
			if !ok || len(digest) != 64 || !pr.FullOID(digest) {
				return errors.New("invalid successor branch")
			}
		}
	}
	state := "unlanded"
	target := fmt.Sprintf("--pr %d", c.PR)
	if c.PR == 0 {
		target = "--branch " + c.Branch
	}
	r.Command = "stackit merge abort " + target + " --head " + c.SHA
	switch {
	case base == c.SHA:
		state = externalLanded
		r.Command = ""
		if c.PR > 0 {
			r.Command = "stackit merge finalize " + target + " --head " + c.SHA
		}
	case r.PRState == string(git.PRStateMerged):
		state = "merged_without_ancestry"
		r.Command = ""
	case r.Successor != "":
		state = "superseded"
		r.Command = "stackit merge status --branch " + r.Successor
	case info != nil && info.State != nil && *info.State == git.PRStateClosed:
		state = "aborted"
	}
	var names []string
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
		action := "preserve_changed"
		if e.matches(p, m) && !p.Draft {
			action = string(p.State)
			if state == externalLanded && p.State == git.PRStateOpen {
				action = "close"
			}
		}
		lock, err := e.metadata(ctx, s.remote[git.MetadataRefName(m.Branch)])
		if err != nil {
			return err
		}
		pi := lock.GetPrInfo()
		r.Results = append(r.Results, MemberResult{PR: m.PR, Action: action, RemoteHead: refs[headRef(m.Branch)], Locked: pi != nil && pi.MergeBranch != nil && *pi.MergeBranch == c.Branch})
	}
	e.success(state)
	return nil
}
