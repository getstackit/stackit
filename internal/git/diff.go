package git

import (
	"context"
	"fmt"
	"strings"
)

const (
	gitCmdLog = "log"
	noExtDiff = "--no-ext-diff"
)

// RevRange is a base..head revision range. Functions that walk or diff a
// range take it instead of two adjacent strings so the direction is explicit
// at every call site — transposed base/head reads wrong instead of silently
// reversing the diff.
type RevRange struct {
	Base string
	Head string
}

// String returns the git "base..head" range notation.
func (r RevRange) String() string {
	return r.Base + ".." + r.Head
}

// DiffFormat selects how ShowDiff renders the difference between two trees.
type DiffFormat int

const (
	// DiffFormatPatch renders the full patch.
	DiffFormatPatch DiffFormat = iota
	// DiffFormatStat renders a per-file --stat summary.
	DiffFormatStat
)

// CommitLogFormat selects how ShowCommits renders each commit in a range.
type CommitLogFormat int

const (
	// CommitLogOneline renders "<short sha> - <subject>" per commit.
	CommitLogOneline CommitLogFormat = iota
	// CommitLogPatch renders each commit with its full patch (-p).
	CommitLogPatch
	// CommitLogStat renders each commit with a per-file --stat summary.
	CommitLogStat
)

// ShowDiff diffs the trees at rr.Base and rr.Head (two-endpoint form, not
// the merge-base "..." form).
func (r *runner) ShowDiff(ctx context.Context, rr RevRange, format DiffFormat) (string, error) {
	args := []string{"--no-pager", gitCmdDiff, "--color=always", noExtDiff}
	if format == DiffFormatStat {
		args = append(args, "--stat")
	}
	args = append(args, rr.Base, rr.Head, "--")
	return r.Run(ctx, args...)
}

func (r *runner) ShowCommits(ctx context.Context, rr RevRange, format CommitLogFormat) (string, error) {
	base, head := rr.Base, rr.Head
	args := []string{"--no-pager", gitCmdLog, "--color=always"}
	switch format {
	case CommitLogStat:
		args = append(args, "--stat")
	case CommitLogPatch:
		args = append(args, "-p")
	default:
		args = append(args, "--pretty=format:%h - %s")
	}

	// If base is empty, use head~ (parent commit) for trunk
	baseRef := base
	if base == "" {
		baseRef = head + "~"
	}
	args = append(args, fmt.Sprintf("%s..%s", baseRef, head))
	args = append(args, "--")
	return r.Run(ctx, args...)
}

// rawPatchArgs builds a `git diff` whose patch can be parsed and re-applied:
// external diff drivers and textconv filters replace the patch with output meant
// for reading. Config that affects patches is overridden by parsedOutputConfig.
func rawPatchArgs(args ...string) []string {
	return append([]string{gitCmdDiff, noExtDiff, "--no-textconv"}, args...)
}

func (r *runner) GetStagedDiff(ctx context.Context, files ...string) (string, error) {
	args := rawPatchArgs("--cached")
	if len(files) > 0 {
		args = append(args, "--")
		args = append(args, files...)
	}
	return r.RunRaw(ctx, args...)
}

func (r *runner) GetUnstagedDiff(ctx context.Context, files ...string) (string, error) {
	args := rawPatchArgs()
	if len(files) > 0 {
		args = append(args, "--")
		args = append(args, files...)
	}
	return r.RunRaw(ctx, args...)
}

// GetUnstagedDiffBinary returns the unstaged (index->worktree) diff with full
// binary content (`git diff --binary`). Plain `git diff` emits only a
// "Binary files ... differ" placeholder for binary files, which `git apply`
// refuses ("cannot apply binary patch ... without full index line"). The
// `--binary` form embeds a `GIT binary patch` that round-trips through
// `git apply`, so callers that reapply the captured diff to the working tree
// (e.g. absorb's stash fallback) must use this instead of GetUnstagedDiff.
func (r *runner) GetUnstagedDiffBinary(ctx context.Context, files ...string) (string, error) {
	args := rawPatchArgs("--binary")
	if len(files) > 0 {
		args = append(args, "--")
		args = append(args, files...)
	}
	return r.RunRaw(ctx, args...)
}

// GetDiffBetween returns the raw diff between two refs.
// Unlike ShowDiff, this returns uncolored output suitable for parsing.
func (r *runner) GetDiffBetween(ctx context.Context, rr RevRange, files ...string) (string, error) {
	base, head := rr.Base, rr.Head
	args := rawPatchArgs(base, head)
	if len(files) > 0 {
		args = append(args, "--")
		args = append(args, files...)
	}
	return r.RunRaw(ctx, args...)
}

// ReadCommitPatches reads a batch of single-parent diffs keyed by commit ID.
// Verify both endpoints before using log's implicit parent in place of diff.
func (r *runner) ReadCommitPatches(ctx context.Context, commits ...CommitNode) (map[string]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	args := []string{gitCmdLog, "--no-walk=unsorted", "--format=%x00%H %P%x00", "--no-notes",
		"--no-decorate", "-p", noExtDiff, "--no-textconv"}
	for _, commit := range commits {
		if len(commit.Parents) != 1 || !isHexSHA(commit.SHA) {
			return nil, fmt.Errorf("expected a single-parent commit ID, got %q", commit.SHA)
		}
		args = append(args, commit.SHA)
	}
	out, err := r.RunRaw(ctx, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	// A file forced to text can contain NULs. Reject the whole batch on
	// unexpected framing so the caller can use ordinary two-endpoint diffs.
	parts := strings.SplitN(out, "\x00", 2*len(commits)+2)
	if len(parts) != 2*len(commits)+1 || parts[0] != "" {
		return nil, fmt.Errorf("unexpected patch framing for %d commits", len(commits))
	}
	patches := make(map[string]string, len(commits))
	for i, commit := range commits {
		if parts[2*i+1] != commit.SHA+" "+commit.Parents[0] {
			return nil, fmt.Errorf("unexpected patch endpoints for %s", commit.SHA)
		}
		patch := parts[2*i+2]
		switch {
		case patch == "\n":
			patch = ""
		case strings.HasPrefix(patch, "\n\ndiff --git "):
			patch = patch[2:]
		default:
			return nil, fmt.Errorf("unexpected patch header for %s", commit.SHA)
		}
		patches[commit.SHA] = patch
	}
	return patches, nil
}
