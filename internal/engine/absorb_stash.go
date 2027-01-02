package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// AbsorbStash identifies a single recovery point even if another worktree
// pushes a new stash during the rewrite.
type AbsorbStash struct {
	SHA        string
	Branch     string
	ref        string
	refreshTip string
	Legacy     bool
}

func (e *engineImpl) absorbRef() string {
	return fmt.Sprintf("refs/stackit/absorb/%x", sha256.Sum256([]byte(git.GetGitDir(e.RepoRoot()))))
}

func (e *engineImpl) absorbMarker() string {
	// The stash stack is shared by all worktrees. Don't pick up a sibling's recovery.
	return fmt.Sprintf("stackit-absorb-temp %x ", sha256.Sum256([]byte(git.GetGitDir(e.RepoRoot()))))
}

func (e *engineImpl) PendingAbsorb(ctx context.Context) (AbsorbStash, error) {
	ref := e.absorbRef()
	refs, err := e.git.ListRefs(ctx, ref)
	if err != nil {
		return AbsorbStash{}, err
	}
	if sha := refs[ref]; sha != "" {
		message, err := e.git.Run(ctx, "show", "-s", "--format=%s%n%b", sha)
		if err != nil {
			return AbsorbStash{}, err
		}
		branch, body, _ := strings.Cut(message, "\n")
		_, tip, _ := strings.Cut(body, "refresh ")
		if branch == "" {
			return AbsorbStash{}, fmt.Errorf("missing branch for absorb recovery %s", ref)
		}
		return AbsorbStash{SHA: sha, Branch: branch, ref: ref, refreshTip: tip}, nil
	}
	// An older version may have stopped with a shared stash. Restore by
	// object ID but never remove a positional entry from the shared list.
	list, err := e.git.Run(ctx, "stash", "list", "--format=%gd%x00%H%x00%gs")
	if err != nil {
		return AbsorbStash{}, err
	}
	marker := e.absorbMarker()
	for line := range strings.SplitSeq(list, "\n") {
		fields := strings.SplitN(line, "\x00", 3)
		if len(fields) != 3 {
			continue
		}
		_, message, _ := strings.Cut(fields[2], ": ")
		if branch, ok := strings.CutPrefix(message, marker); ok && branch != "" {
			return AbsorbStash{SHA: fields[1], Branch: branch, ref: fields[0], Legacy: true}, nil
		}
	}
	return AbsorbStash{}, nil
}

func (e *engineImpl) SaveAbsorb(ctx context.Context, branch, outputPath string) (AbsorbStash, error) {
	saved, err := e.PendingAbsorb(ctx)
	if err != nil {
		return AbsorbStash{}, err
	}
	if saved.SHA != "" {
		return AbsorbStash{}, fmt.Errorf("previous absorb has pending changes in %s. Recover them before absorbing again", saved.ref)
	}
	ref := e.absorbRef()
	sha, err := e.git.SaveAbsorbStash(ctx, ref, branch, outputPath)
	if err != nil {
		return AbsorbStash{}, err
	}
	return AbsorbStash{SHA: sha, Branch: branch, ref: ref}, nil
}

// RestoreAbsorb keeps the recovery stash until the complete restore succeeds.
func (e *engineImpl) RestoreAbsorb(ctx context.Context, saved AbsorbStash) error {
	branch, err := e.git.GetCurrentBranch(ctx)
	if err != nil {
		return err
	}
	if branch != saved.Branch {
		return fmt.Errorf("return to %s before restoring absorb changes", saved.Branch)
	}
	if saved.Legacy {
		return e.git.StashApplyRef(ctx, saved.SHA, git.StashApplyWithIndex)
	}
	if err := e.restoreRemaining(ctx, saved); err != nil {
		return err
	}
	return e.git.UpdateRefs(ctx, []git.RefUpdate{{RefName: saved.ref, OldSHA: saved.SHA, IsDelete: true}}, "finish absorb")
}

// A stash contains the original HEAD, index, worktree and untracked files.
// Subtract the accepted patch from the staged diff using a temporary index.
// The remaining diff includes even changes with no textual hunks, such as
// renames, chmod, empty files and binary deletions.
func (e *engineImpl) remainingStash(ctx context.Context, saved AbsorbStash, applied git.Hunks, refreshTip string) (AbsorbStash, error) {
	sha := saved.SHA
	dir, err := os.MkdirTemp("", "stackit-absorb-index-*")
	if err != nil {
		return saved, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	patchFile := filepath.Join(dir, "accepted.patch")
	if err := os.WriteFile(patchFile, []byte(applied.Patch()), 0600); err != nil {
		return saved, err
	}
	if _, err := e.git.RunWithEnv(ctx, env, "read-tree", sha+"^1"); err != nil {
		return saved, err
	}
	if _, err := e.git.RunWithEnv(ctx, env, "apply", "--whitespace=nowarn", "--cached", patchFile); err != nil {
		return saved, err
	}
	tree, err := e.git.RunWithEnv(ctx, env, "write-tree")
	if err != nil {
		return saved, err
	}
	// Preserve the stash layout. Its first parent is now the original
	// tree plus the accepted hunks, even if they landed on another branch.
	base, err := e.git.Run(ctx, "commit-tree", tree, "-p", sha+"^1", "-m", "absorbed hunks")
	if err != nil {
		return saved, err
	}
	args := []string{"commit-tree", sha + "^{tree}", "-p", base, "-p", sha + "^2", "-p", sha + "^3", "-m", saved.Branch}
	if refreshTip != "" {
		args = append(args, "-m", "refresh "+refreshTip)
	}
	saved.SHA, err = e.git.Run(ctx, args...)
	saved.refreshTip = refreshTip
	return saved, err
}

func (e *engineImpl) restoreRemaining(ctx context.Context, saved AbsorbStash) error {
	dir, err := os.MkdirTemp("", "stackit-absorb-restore-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	sha := saved.SHA
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	patchFile := filepath.Join(dir, "layer.patch")
	status, err := e.absorbRestoreStatus(ctx, saved)
	if err != nil {
		return err
	}
	// On retry, replay the patches in a throwaway index. A layer already
	// on disk must match the whole expected tree before we skip it.
	resume := status.Staged || status.Unstaged
	if resume {
		if _, err = e.git.RunWithEnv(ctx, env, "read-tree", "HEAD"); err != nil {
			return err
		}
	}
	for _, layer := range []struct {
		from, to string
		index    bool
	}{{sha + "^1", sha + "^2", true}, {sha + "^2", sha, false}} {
		patch, err := e.git.RunRaw(ctx, "diff", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv", layer.from, layer.to, "--")
		if err != nil {
			return err
		}
		if patch != "" {
			if err = os.WriteFile(patchFile, []byte(patch), 0600); err != nil {
				return err
			}
		}
		if resume && (layer.index || status.Unstaged) {
			if patch != "" {
				if _, err = e.git.RunWithEnv(ctx, env, "apply", "--whitespace=nowarn", "--cached", patchFile); err != nil {
					return err
				}
			}
			tree, err := e.git.RunWithEnv(ctx, env, "write-tree")
			if err != nil {
				return err
			}
			args := []string{"diff", "--name-only", "--no-renames"}
			if layer.index {
				args = append(args, "--cached")
			}
			changed, err := e.git.Run(ctx, append(args, tree, "--")...)
			if err != nil {
				return err
			}
			if changed != "" {
				return fmt.Errorf("save your local changes before aborting. Absorb stash %s is intact", sha)
			}
			continue
		}
		if patch == "" {
			continue
		}
		// Never let apply.whitespace=fix rewrite saved user edits.
		args := []string{"apply", "--whitespace=nowarn"}
		if layer.index {
			args = append(args, "--index")
		}
		if _, err := e.git.Run(ctx, append(args, patchFile)...); err != nil {
			return err
		}
	}
	// The third parent holds the untracked snapshot, even when empty.
	untracked, err := e.git.RunRaw(ctx, "ls-tree", "-r", "--name-only", "-z", sha+"^3")
	if err != nil {
		return err
	}
	if untracked != "" {
		n, err := e.git.RestoreUntracked(ctx, sha+"^3")
		if err != nil {
			return err
		}
		if n != strings.Count(untracked, "\x00") {
			// Compare every captured entry, including file modes and symlinks.
			// A previous attempt may have written only part of the capture.
			if _, err = e.git.RunWithEnv(ctx, env, "read-tree", sha+"^3"); err != nil {
				return err
			}
			changed, err := e.git.RunWithEnv(ctx, env, "diff", "--name-only", "--no-ext-diff", "--")
			if err != nil {
				return err
			}
			if changed != "" {
				return errors.New("some untracked files could not be restored without overwriting existing files")
			}
		}
	}
	return nil
}

func (e *engineImpl) absorbRestoreStatus(ctx context.Context, saved AbsorbStash) (git.WorktreeStatus, error) {
	status, err := e.git.ReadWorktreeStatus(ctx)
	if err != nil {
		return status, err
	}
	if status.Staged && !status.Unstaged && saved.refreshTip != "" {
		// The transaction may have finished just before read-tree refreshed
		// this checkout. Only advance the exact old index at the published tip.
		head, err := e.git.Run(ctx, "rev-parse", "HEAD")
		if err != nil {
			return status, err
		}
		old := saved.SHA + "^1^1"
		changed, err := e.git.Run(ctx, "diff", "--cached", "--name-only", old, "--")
		if err != nil {
			return status, err
		}
		if head == saved.refreshTip && changed == "" {
			move := git.BranchRefUpdate{Branch: saved.Branch, ExpectedOld: old, NewRevision: head}
			if err = git.RefreshRestackCheckout(ctx, e.git, git.WorktreePath(e.RepoRoot()), move); err != nil {
				return status, err
			}
			status.Staged = false
		}
	}
	return status, nil
}
