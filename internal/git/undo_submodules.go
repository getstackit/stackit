package git

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// PrepareSubmoduleRestore remembers the index gitlinks before recovery.
// The returned function aligns clean checkouts after abort or undo restores the
// index, including any staged gitlinks captured in the snapshot.
func PrepareSubmoduleRestore(ctx context.Context, repoRoot, command string) (func(context.Context) []error, error) {
	r := &runner{repoRoot: repoRoot}
	recurse, err := r.Run(ctx, "config", "--type=bool", "--get", "submodule.recurse")
	if isExitCode(err, 1) {
		return nil, nil
	}
	if err != nil || recurse != "true" {
		return nil, err
	}
	before, err := r.indexGitlinks(ctx)
	if err != nil || len(before) == 0 {
		return nil, err
	}
	root, err := CanonicalWorktreePath(WorktreePath(repoRoot))
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) []error {
		ctx = WithCommandEnv(ctx, "GIT_NO_LAZY_FETCH=1")
		return r.alignSubmodules(ctx, root, before, command)
	}, nil
}

func (r *runner) alignSubmodules(ctx context.Context, root WorktreePath, before map[string]string, command string) []error {
	after, err := r.indexGitlinks(ctx)
	if err != nil {
		return []error{fmt.Errorf("could not read restored submodule gitlinks: %w", err)}
	}
	var warnings []error
	for _, path := range slices.Sorted(maps.Keys(before)) {
		target := after[path]
		if target == "" || target == before[path] {
			continue
		}
		if err := r.alignSubmodule(ctx, root, path, before[path], target, command); err != nil {
			warnings = append(warnings, fmt.Errorf("could not align submodule %q after %s: %w", path, command, err))
		}
	}
	return warnings
}

func (r *runner) indexGitlinks(ctx context.Context) (map[string]string, error) {
	out, err := r.RunRaw(ctx, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	links := make(map[string]string)
	for entry := range strings.SplitSeq(out, "\x00") {
		if entry, gitlink := strings.CutPrefix(entry, "160000 "); gitlink {
			sha, stageAndPath, _ := strings.Cut(entry, " ")
			if path, resolved := strings.CutPrefix(stageAndPath, "0\t"); resolved {
				links[path] = sha
			}
		}
	}
	return links, nil
}

func (r *runner) alignSubmodule(ctx context.Context, root WorktreePath, path, before, target, command string) error {
	dir := filepath.Join(root.String(), filepath.FromSlash(path))
	if _, err := os.Lstat(filepath.Join(dir, ".git")); errors.Is(err, os.ErrNotExist) {
		// An uninitialized submodule has no checkout to move.
		return nil
	} else if err != nil {
		return err
	}
	// Verify that Git actually opened this checkout, and that its path has
	// not been replaced by a symlink to a different repository.
	top, err := r.RunRaw(ctx, "-C", dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if strings.TrimSuffix(top, "\n") != dir {
		return errors.New("the submodule path does not identify its own checkout")
	}
	head, err := r.Run(ctx, "-C", dir, "rev-parse", "--verify", "HEAD")
	if err != nil || head == target {
		return err
	}
	if head != before {
		return errors.New("its checkout already differed from the previous gitlink")
	}
	status, err := r.RunRaw(ctx, "--no-optional-locks", "-C", dir, "status", "--porcelain", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("its working tree or index has local changes")
	}
	commit, err := r.Run(ctx, "-C", dir, "rev-parse", "--verify", target+"^{commit}")
	if err != nil || commit != target {
		return fmt.Errorf("commit %s is unavailable locally", target)
	}
	// Git's recursive switch can reset nested checkouts. Instead, compare
	// each level's index around its own switch and repeat the same checks.
	nested := &runner{repoRoot: dir}
	links, err := nested.indexGitlinks(ctx)
	if err != nil {
		return err
	}
	// A non-forcing checkout refuses collisions, including with ignored
	// files, and detaching leaves any named branch at its original commit.
	_, err = r.Run(ctx, "-C", dir, "switch", "--detach", "--no-overwrite-ignore", "--no-recurse-submodules", "--", target)
	if err != nil || len(links) == 0 {
		return err
	}
	return errors.Join(nested.alignSubmodules(ctx, WorktreePath(dir), links, command)...)
}
