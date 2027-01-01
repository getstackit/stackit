package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

// Resume only on an explicit attach of the original stack. Never infer
// ownership from the directory name alone, or remove files on a retry.
func resumeAttach(ctx context.Context, deps Deps, cfg RepoConfig, opts AttachOptions, anchor engine.Branch) (*WorktreeResult, error) {
	eng := deps.Engine
	owners, err := eng.WorktreeOwnershipByStackRoot(ctx)
	if err != nil {
		return nil, err
	}
	if _, exists := owners[anchor.Name()]; exists || opts.Branch == anchor.Name() {
		return nil, fmt.Errorf("branch %s is already a worktree anchor", anchor.Name())
	}
	roots := eng.Graph(ctx, engine.SortStrategyAlphabetical).Children(anchor)
	if len(roots) != 1 {
		return nil, errors.New("cannot resume attachment without a single stack root")
	}
	root := roots[0]
	name := opts.Name
	if name == "" {
		name = root
	}
	if name == "." || name == ".." || strings.ContainsAny(name, "/\\:*?\"<>|") {
		return nil, errors.New("invalid worktree name")
	}
	path := worktreePathForName(cfg.WorktreeBasePath(), deps.RepoRoot, name)
	canonical, err := git.CanonicalWorktreePath(path)
	if err != nil {
		return nil, err
	}
	for _, owner := range owners {
		if owner.Err != nil {
			return nil, owner.Err
		}
		if owner.Worktree.Name.String() == name {
			return nil, fmt.Errorf("worktree with name %q already exists", name)
		}
	}
	list, err := eng.ListWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	found := false
	for _, wt := range list {
		if wt.Branch == "" || eng.GetStackRootForBranch(eng.GetBranch(wt.Branch)) != anchor.Name() {
			continue
		}
		actual, err := git.CanonicalWorktreePath(wt.Path)
		if err != nil || found || wt.Prunable || wt.Branch != root || actual != canonical || list.IsMain(wt.Path) {
			return nil, fmt.Errorf("cannot resume attachment: inspect the existing checkout at %s", wt.Path)
		}
		found = true
	}
	if found {
		// Git can record the branch and linked path before finishing the
		// checkout. Check the index and files before publishing ownership.
		dirty, err := eng.WorktreeHasTrackedChanges(ctx, canonical)
		if err != nil {
			return nil, fmt.Errorf("cannot resume attachment at %s: %w", path, err)
		}
		if dirty {
			return nil, fmt.Errorf("cannot resume attachment at %s: the checkout has missing or changed tracked files. Run 'git status' there, save your changes, then restore the tracked files and retry the attachment", path)
		}
	} else {
		if _, err := os.Lstat(path.String()); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot resume attachment at %s: expected a missing directory", path)
		}
		if err := eng.AddWorktree(ctx, path, root, git.WorktreeAttached); err != nil {
			return nil, err
		}
	}
	reg := engine.WorktreeRegistration{AnchorBranch: anchor.Name(), Path: path, Name: engine.WorktreeName(name)}
	if err := eng.RegisterWorktree(ctx, reg); err != nil {
		return nil, err
	}
	deps.Out.Success("Recovered attachment of %s at %s", root, path)
	return &WorktreeResult{AnchorBranch: anchor.Name(), Path: path, Name: name, Resumed: true}, nil
}
