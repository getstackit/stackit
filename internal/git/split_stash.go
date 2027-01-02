package git

import (
	"context"
	"errors"
	"fmt"
)

// SplitSelection pins the selected hunks outside the repository-wide stash
// list. A second worktree may push or pop a stash at any point during split.
type SplitSelection struct {
	Ref string
	SHA string
}

func (r *runner) SaveSplit(ctx context.Context, marker string) (SplitSelection, error) {
	var saved SplitSelection
	tree, err := r.Run(ctx, "write-tree")
	if err != nil {
		return saved, err
	}
	base, err := r.Run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return saved, err
	}
	// Build a staged-only stash. Both the index and worktree trees are
	// exactly the selection, so Git can merge it onto either split base.
	index, err := r.Run(ctx, "commit-tree", tree, "-p", base, "-m", "index for "+marker)
	if err != nil {
		return saved, err
	}
	sha, err := r.Run(ctx, "commit-tree", tree, "-p", base, "-p", index, "-m", marker)
	if err != nil {
		return saved, err
	}
	patch, err := r.RunRaw(ctx, "diff", "--binary", "--no-ext-diff", "--no-textconv", "--no-renames", base, sha, "--")
	if err != nil {
		return saved, err
	}
	if patch == "" {
		return saved, errors.New("no changes staged for split")
	}
	saved = SplitSelection{Ref: "refs/stackit/split/" + marker, SHA: sha}
	if err := r.UpdateRefs(ctx, []RefUpdate{{RefName: saved.Ref, NewSHA: sha, MustNotExist: true}}, marker); err != nil {
		return SplitSelection{}, err
	}

	// Reverse only the selected changes. Unstaged hunks in the same file
	// must stay on disk for the remaining commit.
	if _, err = r.runStdin(ctx, patch, "apply", "--reverse", "--whitespace=nowarn"); err == nil {
		_, err = r.Run(ctx, "reset", "--quiet", base, "--", ".")
	}
	if err != nil {
		return saved, fmt.Errorf("selection retained at %s: %w", saved.Ref, err)
	}
	return saved, nil
}

func (r *runner) RestoreSplit(ctx context.Context, saved SplitSelection) error {
	if saved.Ref == "" || saved.SHA == "" {
		return errors.New("missing split selection")
	}
	return r.StashApplyRef(ctx, saved.SHA, StashApplyWorktreeOnly)
}

// FinishSplit drops the recovery ref only after the selection is reachable
// from a branch. Applying it into a worktree alone is not durable.
func (r *runner) FinishSplit(ctx context.Context, saved SplitSelection) error {
	return r.UpdateRefs(ctx, []RefUpdate{{RefName: saved.Ref, OldSHA: saved.SHA, IsDelete: true}}, "finish split")
}
