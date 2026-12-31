package git

import (
	"context"
	"errors"
	"strings"
)

// ReplayResult points to a private commit or the paths that prevented replay.
type ReplayResult struct {
	Tip       string
	Conflicts []string
}

// PreviewModification applies only the chosen index delta to the target.
// With --into, HEAD includes descendants that must stay out of the amendment.
func (c *WorktreeComparison) PreviewModification(ctx context.Context, target string, all, update bool) (ReplayResult, error) {
	root := WorktreePath(c.git.repoRoot)
	stage := ""
	if all {
		stage = "-A"
	} else if update {
		stage = "-u"
	}
	state, err := c.capture(ctx, root, stage)
	if err != nil {
		return ReplayResult{}, err
	}
	tree := state.Staged
	if stage != "" {
		tree = state.Working
	}
	tip, err := c.run(ctx, root, "commit-tree", tree, "-p", state.Head, "-m", "preview")
	if err != nil {
		return ReplayResult{}, err
	}
	if target == state.Head {
		return ReplayResult{Tip: tip}, nil
	}
	return c.pick(ctx, state.Head, target, tip)
}

// Replay applies each individual change against its original parent, stopping
// at the first conflict. A merge commit needs a separate replay policy.
func (c *WorktreeComparison) Replay(ctx context.Context, base, head, onto string) (ReplayResult, error) {
	if base == "" || onto == "" {
		return ReplayResult{}, errors.New("missing replay boundary")
	}
	root := WorktreePath(c.git.repoRoot)
	if _, err := c.run(ctx, root, "merge-base", "--is-ancestor", base, head); err != nil {
		return ReplayResult{}, err
	}
	if base == onto {
		return ReplayResult{Tip: head}, nil
	}
	log, err := c.run(ctx, root, "rev-list", "--reverse", "--parents", base+".."+head)
	if err != nil {
		return ReplayResult{}, err
	}
	result := ReplayResult{Tip: onto}
	for line := range strings.SplitSeq(log, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != base {
			return ReplayResult{}, errors.New("nonlinear replay")
		}
		result, err = c.pick(ctx, base, result.Tip, fields[0])
		if err != nil || len(result.Conflicts) > 0 {
			return result, err
		}
		base = fields[0]
	}
	return result, nil
}

// PreviewMerge uses Git's natural merge base for a fold, including when
// the parent advanced independently since the child was created.
func (c *WorktreeComparison) PreviewMerge(ctx context.Context, onto, change string) (ReplayResult, error) {
	return c.pick(ctx, "", onto, change)
}

func (c *WorktreeComparison) pick(ctx context.Context, base, onto, change string) (ReplayResult, error) {
	root := WorktreePath(c.git.repoRoot)
	args := []string{"merge-tree", "--write-tree", "-z", "--name-only", "--no-messages"}
	if base != "" {
		args = append(args, "--merge-base="+base)
	}
	raw, err := c.run(ctx, root, append(args, onto, change)...)
	if err != nil {
		cmd, ok := errors.AsType[*CommandError](err)
		if ok && isExitCode(err, 1) {
			_, names, _ := strings.Cut(cmd.Stdout, "\x00")
			if names = strings.TrimRight(names, "\x00"); names != "" {
				return ReplayResult{Conflicts: strings.Split(names, "\x00")}, nil
			}
		}
		return ReplayResult{}, err
	}
	tree, _, _ := strings.Cut(raw, "\x00")
	tip, err := c.run(ctx, root, "commit-tree", tree, "-p", onto, "-m", "preview")
	return ReplayResult{Tip: tip}, err
}
