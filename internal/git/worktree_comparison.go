package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// WorktreeComparison keeps the index, synthetic commits and merge results in
// a private directory. In particular an untracked secret must not become a
// dangling blob in the user's repository.
type WorktreeComparison struct {
	git *runner
	dir string
	env []string
}

func NewWorktreeComparison(repo string) (*WorktreeComparison, error) {
	dir, err := os.MkdirTemp("", "stackit-compare-*")
	if err != nil {
		return nil, err
	}
	objects := filepath.Join(GetGitCommonDir(repo), "objects")
	if strings.ContainsRune(objects, os.PathListSeparator) {
		objects = strconv.Quote(objects)
	}
	return &WorktreeComparison{git: &runner{repoRoot: repo}, dir: dir, env: []string{
		"GIT_INDEX_FILE=" + filepath.Join(dir, "index"),
		"GIT_OBJECT_DIRECTORY=" + dir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + objects,
		"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1",
		"GIT_AUTHOR_NAME=Stackit", "GIT_AUTHOR_EMAIL=stackit@localhost",
		"GIT_COMMITTER_NAME=Stackit", "GIT_COMMITTER_EMAIL=stackit@localhost",
	}}, nil
}

func (c *WorktreeComparison) Close() error { return os.RemoveAll(c.dir) }

func (c *WorktreeComparison) run(ctx context.Context, path WorktreePath, args ...string) (string, error) {
	cmd := gitCommand(append([]string{"-C", path.String(), "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + filepath.Join(c.dir, "no-hooks")}, args...)...)
	cmd.env = c.env
	cmd.raw = true
	out, err := c.git.exec(ctx, cmd)
	return strings.TrimSuffix(out, "\n"), err
}

// ComparisonState pins all inputs. Comparing a second capture detects edits
// even if both passes have exactly the same porcelain status.
type ComparisonState struct {
	Branch    string
	Head      string
	Committed string
	Staged    string
	Working   string
}

func (c *WorktreeComparison) Capture(ctx context.Context, path WorktreePath) (ComparisonState, error) {
	return c.capture(ctx, path, "-A")
}

func (c *WorktreeComparison) capture(ctx context.Context, path WorktreePath, stage string) (ComparisonState, error) {
	var state ComparisonState
	if _, err := os.Stat(filepath.Join(path.String(), ".git")); err != nil {
		return state, err
	}
	sourceIndex := filepath.Join(GetGitDir(path.String()), "index")
	original, err := os.Stat(sourceIndex)
	if err != nil {
		return state, err
	}
	index, err := os.ReadFile(sourceIndex)
	if err != nil {
		return state, fmt.Errorf("read index: %w", err)
	}
	indexPath := filepath.Join(c.dir, "index")
	if err := os.WriteFile(indexPath, index, 0o600); err != nil {
		return state, err
	}
	refs, err := c.run(ctx, path, "rev-parse", "HEAD", "HEAD^{tree}")
	if err != nil {
		return state, err
	}
	state.Head, state.Committed, _ = strings.Cut(refs, "\n")
	ref, err := c.run(ctx, path, "symbolic-ref", "HEAD")
	if err != nil {
		return state, err
	}
	state.Branch = strings.TrimPrefix(ref, "refs/heads/")
	state.Staged, err = c.run(ctx, path, "write-tree")
	if err != nil {
		return state, err
	}
	if stage == "" {
		return state, nil
	}
	// Copying the index gives it a new timestamp, defeating Git's racy
	// timestamp check for same-size edits made just after checkout. Make
	// Git verify the content of entries at or after the original index time.
	stamp := original.ModTime().Truncate(time.Second)
	if err := os.Chtimes(indexPath, stamp, stamp); err != nil {
		return state, err
	}
	if _, err = c.run(ctx, path, "add", stage, "--", "."); err != nil {
		return state, err
	}
	state.Working, err = c.run(ctx, path, "write-tree")
	return state, err
}

// ComparisonLayer is one distinct version of the checkout. Paths are relative
// to the last inherited commit, including both ends of a rename.
type ComparisonLayer struct {
	head               string
	Commit             string
	Paths              []string
	MayRenameDirectory bool
}

func (c *WorktreeComparison) Layers(ctx context.Context, state ComparisonState, base string) ([]ComparisonLayer, error) {
	root := WorktreePath(c.git.repoRoot)
	boundary, err := c.run(ctx, root, "merge-base", base, state.Head)
	if err != nil {
		return nil, err
	}
	var result []ComparisonLayer
	seen := map[string]bool{}
	for _, tree := range []string{state.Working, state.Staged, state.Committed} {
		if seen[tree] {
			continue
		}
		seen[tree] = true
		names, err := c.run(ctx, root, "diff", "--name-status", "--no-renames", "--no-ext-diff", "-z", boundary, tree, "--")
		if err != nil {
			return nil, err
		}
		if names == "" {
			continue
		}
		tip := state.Head
		if tree != state.Committed {
			tip, err = c.run(ctx, root, "commit-tree", tree, "-p", state.Head, "-m", "worktree comparison")
			if err != nil {
				return nil, err
			}
		}
		// With rename detection off, a directory move includes both a
		// deletion below a directory and an addition. Git may relocate
		// files added by a peer even when no exact filenames overlap.
		layer := ComparisonLayer{head: state.Head, Commit: tip}
		var added, removedNested bool
		for names != "" {
			status, rest, ok := strings.Cut(names, "\x00")
			path, remaining, terminated := strings.Cut(rest, "\x00")
			if !ok || !terminated || path == "" {
				return nil, errors.New("invalid worktree diff")
			}
			names = remaining
			layer.Paths = append(layer.Paths, path)
			added = added || status == "A"
			removedNested = removedNested || status == "D" && strings.Contains(path, "/")
		}
		layer.MayRenameDirectory = added && removedNested
		result = append(result, layer)
	}
	return result, nil
}

// SharedPaths first rejects unrelated pairs using the per-checkout path
// sets. Then remove changes inherited from the pair's common history. Use
// the committed heads as inputs so identical untracked additions still count.
func (c *WorktreeComparison) SharedPaths(ctx context.Context, left, right ComparisonLayer) ([]string, error) {
	candidates := sharedPaths(left.Paths, right.Paths)
	if len(candidates) == 0 {
		return nil, nil
	}
	root := WorktreePath(c.git.repoRoot)
	base, err := c.run(ctx, root, "merge-base", left.head, right.head)
	if err != nil {
		return nil, err
	}
	for _, side := range []ComparisonLayer{left, right} {
		names, err := c.run(ctx, root, "diff", "--name-only", "--no-renames", "--no-ext-diff", "-z", base, side.Commit, "--")
		if err != nil {
			return nil, err
		}
		candidates = sharedPaths(candidates, strings.Split(strings.TrimSuffix(names, "\x00"), "\x00"))
	}
	return candidates, nil
}

// A file on one side can also collide with a directory on the other.
func sharedPaths(left, right []string) []string {
	files := make(map[string]bool, len(left))
	dirs := make(map[string]bool)
	for _, path := range left {
		files[path] = true
		for i := strings.LastIndexByte(path, '/'); i >= 0; i = strings.LastIndexByte(path, '/') {
			path = path[:i]
			dirs[path] = true
		}
	}
	var paths []string
	for _, path := range right {
		if path == "" {
			continue
		}
		if dirs[path] {
			paths = append(paths, path)
			continue
		}
		for {
			if files[path] {
				paths = append(paths, path)
				break
			}
			i := strings.LastIndexByte(path, '/')
			if i < 0 {
				break
			}
			path = path[:i]
		}
	}
	return slices.Compact(paths)
}

// MergeConflicts asks Git's merge machinery about a pair without checking out
// either side. Exit 1 means conflicts. Unsupported Git versions and other
// failures must remain distinguishable from a clean merge.
func (c *WorktreeComparison) MergeConflicts(ctx context.Context, left, right string) ([]string, error) {
	_, err := c.run(ctx, WorktreePath(c.git.repoRoot), "merge-tree", "--write-tree", "-z", "--name-only", "--no-messages", left, right)
	if err == nil {
		return nil, nil
	}
	cmd, ok := errors.AsType[*CommandError](err)
	if !ok || !isExitCode(err, 1) {
		return nil, err
	}
	_, names, ok := strings.Cut(cmd.Stdout, "\x00")
	if !ok || strings.Trim(names, "\x00") == "" {
		return nil, err
	}
	return slices.Compact(strings.Split(strings.TrimRight(names, "\x00"), "\x00")), nil
}
