package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/term"
)

func (r *runner) StageAll(ctx context.Context) error {
	if _, err := r.Run(ctx, "add", "-A"); err != nil {
		return fmt.Errorf("failed to stage all changes: %w", err)
	}
	return nil
}

func (r *runner) StagePatch(ctx context.Context) error {
	return r.RunInteractive(ctx, "add", "-p")
}

func (r *runner) StageTracked(ctx context.Context) error {
	if _, err := r.Run(ctx, "add", "-u"); err != nil {
		return fmt.Errorf("failed to stage tracked changes: %w", err)
	}
	return nil
}

func (r *runner) StageChanges(ctx context.Context, opts StagingOptions) error {
	if len(opts.Paths) > 0 {
		// Paths can contain literal globs, pathspec magic and leading dashes.
		args := make([]string, 0, len(opts.Paths)+2)
		args = append(args, "add", "--")
		for _, name := range opts.Paths {
			args = append(args, ":(top,literal)"+name)
		}
		if _, err := r.Run(ctx, args...); err != nil {
			return fmt.Errorf("stage selected files: %w", err)
		}
		return nil
	}
	if opts.Patch && !opts.All {
		return r.RunInteractive(ctx, "add", "-p")
	}

	if opts.All {
		return r.StageAll(ctx)
	}

	if opts.Update {
		return r.StageTracked(ctx)
	}

	return nil
}

// HasStagedChanges reports whether the index has changes relative to HEAD.
// `git diff --cached --quiet` exits 0 when there are no differences and 1
// when there are; any other non-zero exit is a real failure.
func (r *runner) HasStagedChanges(ctx context.Context) (bool, error) {
	return diffHasChanges(r, ctx, "diff", "--cached", "--quiet")
}

// HasUnstagedChanges reports whether the working tree differs from the index
// (tracked-file modifications only — untracked files are reported via
// HasUntrackedFiles).
func (r *runner) HasUnstagedChanges(ctx context.Context) (bool, error) {
	return diffHasChanges(r, ctx, "diff", "--quiet")
}

func diffHasChanges(r *runner, ctx context.Context, args ...string) (bool, error) {
	_, err := r.Run(ctx, args...)
	if err == nil {
		return false, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("failed to check %v: %w", args, err)
}

func (r *runner) HasUntrackedFiles(ctx context.Context) (bool, error) {
	files, err := r.listUntrackedFiles(ctx)
	if err != nil {
		return false, err
	}
	return len(files) > 0, nil
}

func (r *runner) GetUntrackedFiles(ctx context.Context) ([]string, error) {
	files, err := r.listUntrackedFiles(ctx)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	slices.Sort(files)
	return files, nil
}

// listUntrackedFiles returns all untracked, non-ignored files. Uses
// `git ls-files --others --exclude-standard -z` so paths with newlines or
// shell metacharacters round-trip cleanly.
func (r *runner) listUntrackedFiles(ctx context.Context) ([]string, error) {
	out, err := r.RunRaw(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("failed to list untracked files: %w", err)
	}
	return splitNulTerminated(out), nil
}

// GetUntrackedFilesIn inventories paths a checkout could destroy, including
// ignored files. Collapse untracked directories so ordinary restacks do not
// enumerate every generated file. CheckoutCollision refines overlapping paths.
func (r *runner) GetUntrackedFilesIn(ctx context.Context, worktreePath WorktreePath) ([]string, error) {
	out, err := r.RunRaw(ctx,
		"-C", worktreePath.String(),
		"ls-files", "--others", "--directory", "--no-empty-directory", "-z",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to list untracked files in %s: %w", worktreePath, err)
	}
	return splitNulTerminated(out), nil
}

// PreviewStagedHunks runs the staging flags against a disposable copy of
// the caller's index. A partial selection must start from existing staged edits.
func (r *runner) PreviewStagedHunks(ctx context.Context, opts StagingOptions) ([]Hunk, error) {
	if !opts.Update && !opts.Patch {
		return r.ParseStagedHunks(ctx)
	}
	dir, err := os.MkdirTemp("", "stackit-preview-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path, err := r.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	index := filepath.Join(dir, "index")
	if err := os.WriteFile(index, data, 0600); err != nil {
		return nil, err
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	add := gitCommand("add", "-u")
	if opts.Patch && !opts.Update {
		if !term.IsInteractive() {
			return nil, errors.New("patch preview requires an interactive terminal")
		}
		add = gitCommand("add", "-p")
		add.output = outputTerminal
	}
	add.env = env
	if _, err := r.exec(ctx, add); err != nil {
		return nil, err
	}
	diff := gitCommand(rawPatchArgs("--cached")...)
	diff.env = env
	diff.raw = true
	raw, err := r.exec(ctx, diff)
	if err != nil {
		return nil, err
	}
	return ParseDiffOutput(raw)
}

func (r *runner) ParseStagedHunks(ctx context.Context) ([]Hunk, error) {
	diffOutput, err := r.GetStagedDiff(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get staged diff: %w", err)
	}

	return ParseDiffOutput(diffOutput)
}

// StageHunks stages specific hunks by applying them as patches to the index.
// This allows selective staging without using interactive git add -p.
// New files are handled specially since git apply --cached cannot create files
// that don't exist in the working tree.
func (r *runner) StageHunks(ctx context.Context, hunks []Hunk) error {
	if len(hunks) == 0 {
		return nil
	}

	// Separate new files from modifications
	var newFileHunks []Hunk
	var modHunks []Hunk
	for _, h := range hunks {
		if h.IsNewFile {
			newFileHunks = append(newFileHunks, h)
		} else {
			modHunks = append(modHunks, h)
		}
	}

	// Handle new files: extract content and write to disk, then stage with git add
	for _, h := range newFileHunks {
		if err := r.stageNewFileHunk(ctx, h); err != nil {
			return err
		}
	}

	// Handle modifications with existing git apply --cached
	if len(modHunks) > 0 {
		patch := Hunks(modHunks).Patch()
		if patch != "" {
			// Apply the patch to the index using git apply --cached
			// We use --3way to handle conflicts better
			_, err := r.runStdin(ctx, patch, "apply", "--cached", "--3way")
			if err != nil {
				// Try without --3way as a fallback (some git versions have issues with --3way)
				_, fallbackErr := r.runStdin(ctx, patch, "apply", "--cached")
				if fallbackErr != nil {
					// Check if any files are misdetected new files and handle them
					rescuedHunks, remainingHunks := r.rescueMisdetectedNewFiles(ctx, modHunks)
					if len(rescuedHunks) > 0 {
						// Stage the rescued new files
						for _, h := range rescuedHunks {
							if err := r.stageNewFileHunk(ctx, h); err != nil {
								return fmt.Errorf("failed to stage misdetected new file %s: %w", h.File, err)
							}
						}
						// Try to apply remaining modifications if any
						if len(remainingHunks) > 0 {
							remainingPatch := Hunks(remainingHunks).Patch()
							if remainingPatch != "" {
								_, retryErr := r.runStdin(ctx, remainingPatch, "apply", "--cached")
								if retryErr != nil {
									return fmt.Errorf("failed to apply patch after rescuing new files: %w", retryErr)
								}
							}
						}
						return nil
					}
					return fmt.Errorf("failed to apply patch: %w (note: --3way also failed)", fallbackErr)
				}
			}
		}
	}

	return nil
}

// stageNewFileHunk handles staging a single new file hunk by writing content to disk and staging it.
func (r *runner) stageNewFileHunk(ctx context.Context, h Hunk) error {
	content := h.NewFileContent()
	filePath := filepath.Join(r.getRepoRoot(), h.File)

	// Create parent directories if they don't exist
	if dir := filepath.Dir(filePath); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("failed to create directory for new file %s: %w", h.File, err)
		}
	}

	// Handle symlinks specially (FileMode 120000)
	if h.FileMode == "120000" {
		// For symlinks, the content is the target path
		target := strings.TrimSpace(content)
		if err := os.Symlink(target, filePath); err != nil {
			return fmt.Errorf("failed to create symlink %s: %w", h.File, err)
		}
	} else {
		// Regular file - determine mode (default to 0644)
		fileMode := os.FileMode(0o644)
		if h.FileMode == "100755" {
			fileMode = 0o755
		}

		if err := os.WriteFile(filePath, []byte(content), fileMode); err != nil {
			return fmt.Errorf("failed to write new file %s: %w", h.File, err)
		}
	}

	if _, err := r.Run(ctx, "add", "--", h.File); err != nil {
		return fmt.Errorf("failed to stage new file %s: %w", h.File, err)
	}
	return nil
}

// rescueMisdetectedNewFiles checks if any modification hunks are actually for new files
// that weren't properly detected. Returns hunks that should be treated as new files
// and the remaining modification hunks.
func (r *runner) rescueMisdetectedNewFiles(ctx context.Context, modHunks []Hunk) (newFiles, remaining []Hunk) {
	// Group hunks by file to check each file once
	fileHunks := make(map[string][]Hunk)
	for _, h := range modHunks {
		fileHunks[h.File] = append(fileHunks[h.File], h)
	}

	for file, hunks := range fileHunks {
		// Check if file exists in working tree but not in index
		// This indicates a new file that wasn't properly detected
		existsInIndex, err := r.fileExistsInIndex(ctx, file)
		if err != nil {
			// On error, keep as modification to preserve original behavior
			remaining = append(remaining, hunks...)
			continue
		}

		if !existsInIndex {
			// File doesn't exist in index - treat as new file
			for _, h := range hunks {
				h.IsNewFile = true
				newFiles = append(newFiles, h)
			}
		} else {
			remaining = append(remaining, hunks...)
		}
	}
	return newFiles, remaining
}

// fileExistsInIndex checks if a file exists in the git index. Uses
// `git ls-files --error-unmatch` which exits 1 when the path is not tracked;
// that's the cheapest one-shot index probe. Other non-zero exits (e.g., 128
// for "not a git repo" or argument errors) surface as real errors so callers
// don't silently treat them as "not tracked".
func (r *runner) fileExistsInIndex(ctx context.Context, file string) (bool, error) {
	_, err := r.Run(ctx, "ls-files", "--error-unmatch", "-z", "--", file)
	if err == nil {
		return true, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("failed to read index for %s: %w", file, err)
}

// NewFileContent extracts the file content from a new file hunk.
// It parses the unified diff format and returns only the added lines (without the + prefix).
// Respects the "\ No newline at end of file" marker to preserve files without trailing newlines.
func (h Hunk) NewFileContent() string {
	var lines []string
	hasNoNewlineMarker := false
	for line := range strings.SplitSeq(h.Content, "\n") {
		// Skip the hunk header line (@@ ... @@)
		if strings.HasPrefix(line, "@@") {
			continue
		}
		// Check for the "no newline at end of file" marker
		if line == "\\ No newline at end of file" {
			hasNoNewlineMarker = true
			continue
		}
		// Content has no +++ file header, so "+++x" is an added line reading "++x"
		if added, ok := strings.CutPrefix(line, "+"); ok {
			lines = append(lines, added)
		}
	}
	result := strings.Join(lines, "\n")
	// Add trailing newline only if the original file had one (no marker present)
	if len(lines) > 0 && !hasNoNewlineMarker {
		result += "\n"
	}
	return result
}

// ApplyPatchToWorktree applies a patch to the working tree only (not the
// index) by piping it to `git apply` via stdin. Unlike a stash pop, git apply
// never performs a three-way merge here, so it can never leave conflict
// markers: it applies the patch atomically or fails leaving the working tree
// untouched. An empty patch is a no-op.
func (r *runner) ApplyPatchToWorktree(ctx context.Context, patch string) error {
	if strings.TrimSpace(patch) == "" {
		return nil
	}
	if _, err := r.runStdin(ctx, patch, "apply"); err != nil {
		return fmt.Errorf("failed to apply patch to worktree: %w", err)
	}
	return nil
}

// UnstageAll removes all changes from the staging area.
func (r *runner) UnstageAll(ctx context.Context) error {
	if _, err := r.Run(ctx, "reset"); err != nil {
		return fmt.Errorf("failed to unstage changes: %w", err)
	}
	return nil
}

// StagingPaths enumerates exact paths only when the interactive picker opens.
// Disable rename detection so the two sides of a move are independent choices.
func StagingPaths(ctx context.Context, r Runner) (tracked, untracked []string, err error) {
	out, err := r.RunRaw(ctx, "diff", "--name-only", "-z", "--no-renames", "--")
	if err != nil {
		return nil, nil, fmt.Errorf("list unstaged paths: %w", err)
	}
	untracked, err = r.GetUntrackedFiles(ctx)
	return splitNulTerminated(out), untracked, err
}
