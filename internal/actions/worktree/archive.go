package worktree

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/archive"
	"github.com/getstackit/stackit/internal/worktree/session"
)

func Archive(ctx context.Context, deps Deps, selector WorktreeSelector, restore bool) (archive.Result, error) {
	var result archive.Result
	e, err := getWorktreeEntry(ctx, deps, selector)
	if err != nil {
		return result, err
	}
	path := e.Path.String()
	if !e.Lifecycle.Exists() || e.Lifecycle.NeedsRepair() || e.Lifecycle.IsCurrent() || git.IsMainWorktree(e.Path, deps.RepoRoot) {
		return result, errors.New("expected a healthy managed checkout other than the current one")
	}
	admin := git.GetGitDir(path)
	if filepath.Dir(admin) != filepath.Join(git.GetGitCommonDir(deps.RepoRoot), "worktrees") {
		return result, errors.New("not a linked worktree of this repository")
	}
	err = session.WithCheckoutLock(e.Path, func() error {
		if restore != archive.Exists(e.Path) {
			return errors.New("unexpected archive state")
		}
		if !restore {
			if reason := session.Read(e.Path).RemovalBlocker(); reason != "" {
				return errors.New(reason)
			}
		}
		if op, err := gitOperation(path); err != nil {
			return err
		} else if op != "" {
			return fmt.Errorf("cannot change archive during %s", op)
		}
		if e.CurrentBranch == "" || deps.Engine.GetStackRootForBranch(deps.Engine.GetBranch(e.CurrentBranch)) != e.AnchorBranch {
			return errors.New("checkout is outside its registered stack")
		}
		r := git.NewRunnerWithPath(path, deps.Log)
		unmerged, err := r.Run(ctx, "ls-files", "--unmerged")
		if err != nil {
			return err
		}
		if unmerged != "" {
			return errors.New("resolve the unmerged index before archiving")
		}
		result, err = archive.Park(ctx, e.Path, restore)
		return err
	})
	return result, err
}
