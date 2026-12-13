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
	SHA    string
	Branch string
	ref    string
}

func (e *engineImpl) absorbMarker() string {
	// The stash stack is shared by all worktrees. Don't pick up a sibling's recovery.
	return fmt.Sprintf("stackit-absorb-temp %x ", sha256.Sum256([]byte(git.GetGitDir(e.RepoRoot()))))
}

func (e *engineImpl) PendingAbsorb(ctx context.Context) (AbsorbStash, error) {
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
			return AbsorbStash{SHA: fields[1], Branch: branch, ref: fields[0]}, nil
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
	message := e.absorbMarker() + branch
	if outputPath == "" {
		_, err = e.git.StashPush(ctx, message)
	} else {
		_, err = e.git.Run(ctx, "stash", "push", "-u", "-m", message, "--", ":(top,literal,exclude)"+outputPath)
	}
	if err != nil {
		return AbsorbStash{}, err
	}
	saved, err = e.PendingAbsorb(ctx)
	if err != nil {
		return AbsorbStash{}, err
	}
	if saved.Branch != branch || saved.SHA == "" {
		return AbsorbStash{}, errors.New("could not verify absorb stash. Check git stash list before continuing")
	}
	return saved, nil
}

// RestoreAbsorb keeps the recovery stash until the complete restore succeeds.
func (e *engineImpl) RestoreAbsorb(ctx context.Context, saved AbsorbStash, applied git.Hunks) error {
	branch, err := e.git.GetCurrentBranch(ctx)
	if err != nil {
		return err
	}
	if branch != saved.Branch {
		return fmt.Errorf("return to %s before restoring absorb changes", saved.Branch)
	}
	if len(applied) == 0 {
		if err := e.git.StashApplyRef(ctx, saved.SHA, git.StashApplyWithIndex); err != nil {
			return err
		}
	} else if err := e.restoreRemaining(ctx, saved.SHA, applied); err != nil {
		return err
	}
	current, err := e.PendingAbsorb(ctx)
	if err != nil {
		return err
	}
	if current.SHA != saved.SHA {
		return errors.New("absorb stash changed during restore")
	}
	return e.git.StashDrop(ctx, current.ref)
}

// A stash contains the original HEAD, index, worktree and untracked files.
// Subtract the accepted patch from the staged diff using a temporary index.
// The remaining diff includes even changes with no textual hunks, such as
// renames, chmod, empty files and binary deletions.
func (e *engineImpl) restoreRemaining(ctx context.Context, sha string, applied git.Hunks) error {
	dir, err := os.MkdirTemp("", "stackit-absorb-index-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	patchFile := filepath.Join(dir, "accepted.patch")
	if err := os.WriteFile(patchFile, []byte(applied.Patch()), 0600); err != nil {
		return err
	}
	if _, err := e.git.RunWithEnv(ctx, env, "read-tree", sha+"^1"); err != nil {
		return err
	}
	if _, err := e.git.RunWithEnv(ctx, env, "apply", "--whitespace=nowarn", "--cached", patchFile); err != nil {
		return err
	}
	tree, err := e.git.RunWithEnv(ctx, env, "write-tree")
	if err != nil {
		return err
	}
	for _, layer := range []struct {
		from, to string
		index    bool
	}{{tree, sha + "^2", true}, {sha + "^2", sha, false}} {
		patch, err := e.git.RunRaw(ctx, "diff", "--binary", "--no-renames", "--no-ext-diff", "--no-textconv", layer.from, layer.to, "--")
		if err != nil {
			return err
		}
		if patch == "" {
			continue
		}
		if err := os.WriteFile(patchFile, []byte(patch), 0600); err != nil {
			return err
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
	// StashPush always uses -u and writes the third parent even when empty.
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
			return errors.New("some untracked files could not be restored without overwriting existing files")
		}
	}
	return nil
}
