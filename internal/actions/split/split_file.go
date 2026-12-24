package split

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/actions"
	handlerBase "github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/xslices"
)

// splitByFileOptions contains options for the splitByFile operation
type splitByFileOptions struct {
	// AsSibling creates the split branch as a sibling instead of a parent.
	// When true, the extracted files go to a new branch on the same parent,
	// and the original branch is unchanged (files are NOT removed).
	AsSibling bool
	// Direction specifies whether to create the split branch above (child) or below (parent).
	// Only applies when AsSibling is false. Default (empty) is below (parent).
	Direction Direction
	// Name specifies a custom name for the split branch.
	// If empty, defaults to "{original}_split".
	Name string
	// Message specifies a custom commit message for the extraction.
	// If empty, reuse the original commit messages.
	Message string
	// DryRun shows what would happen without executing the split.
	DryRun bool
}

// splitByFile extracts the selected files' diff hunks into a parent or child.
// Sibling mode copies the selection and leaves the original branch untouched.
func splitByFile(ctx context.Context, branchToSplit engine.Branch, pathspecs []string, eng changeSplitEngine, opts splitByFileOptions) (_ string, err error) {
	originalStackID := eng.GetStackID(branchToSplit)
	parentBranchName := branchToSplit.ParentOrTrunk()
	parentBranch := eng.GetBranch(parentBranchName)

	newBranchName := opts.Name
	branchNames := eng.BranchNames()
	if newBranchName == "" {
		newBranchName = branchToSplit.Name() + splitSuffix
		for branchNames.Contains(newBranchName) {
			newBranchName += splitSuffix
		}
	} else if branchNames.Contains(newBranchName) {
		return "", fmt.Errorf("branch %s already exists", newBranchName)
	}

	// Get the diff between parent and branchToSplit (raw output for parsing)
	diffOutput, err := eng.GetDiffBetween(ctx, git.RevRange{Base: parentBranchName, Head: branchToSplit.Name()})
	if err != nil {
		return "", fmt.Errorf("failed to get diff: %w", err)
	}

	allHunks, err := git.ParseDiffOutput(diffOutput)
	if err != nil {
		return "", fmt.Errorf("failed to parse diff: %w", err)
	}

	// Filter hunks to only those for specified files
	filteredHunks := filterHunksByFiles(allHunks, pathspecs)
	if len(filteredHunks) == 0 {
		return "", fmt.Errorf("no changes found for files: %s", strings.Join(pathspecs, ", "))
	}

	var binaryFiles []string
	for _, h := range filteredHunks {
		if h.Binary {
			binaryFiles = append(binaryFiles, h.File)
		}
	}
	if len(binaryFiles) > 0 {
		return "", fmt.Errorf("cannot split binary files by hunk: %s. Exclude these files from the split, or use git commands directly to handle binary files",
			strings.Join(binaryFiles, ", "))
	}

	defaultCommitMessage, err := originalCommitMessage(ctx, branchToSplit)
	if err != nil {
		return "", err
	}
	if defaultCommitMessage == "" {
		defaultCommitMessage = fmt.Sprintf("Split from %s", branchToSplit.Name())
	}

	if opts.DryRun {
		return newBranchName, nil
	}
	split := fileSplit{
		eng:      eng,
		original: branchToSplit,
		name:     newBranchName,
		message:  cmp.Or(opts.Message, defaultCommitMessage),
		stackID:  originalStackID,
	}
	if opts.AsSibling {
		if err := split.createSibling(ctx, parentBranch, filteredHunks); err != nil {
			return "", err
		}
		return newBranchName, nil
	}

	kind := "file-parent"
	var existingChildren engine.BranchNames
	if opts.Direction == DirectionAbove {
		kind = "file-above"
		existingChildren = eng.Graph(ctx, engine.SortStrategyAlphabetical).Children(branchToSplit)
	}

	// Detach and reset branch changes (all changes become unstaged).
	// On any error, the guard restores the original branch (and its ref, once
	// moved) to avoid leaving the user in detached HEAD.
	guard, err := actions.DetachForRewrite(ctx, eng, branchToSplit)
	if err != nil {
		return "", err
	}
	defer guard.RestoreUnlessReleased(ctx, &err)

	if err := eng.StageHunks(ctx, filteredHunks); err != nil {
		return "", fmt.Errorf("failed to stage hunks: %w", err)
	}

	status, err := eng.GetWorkingTreeStatus(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to read working tree status: %w", err)
	}
	if !status.Staged {
		if opts.Direction == DirectionAbove {
			return "", errors.New("no changes staged for extraction")
		}
		return "", fmt.Errorf("no changes staged for files: %s", strings.Join(pathspecs, ", "))
	}
	if !status.HasUnstagedChanges() {
		return "", fmt.Errorf("all changes were selected - nothing would remain on %s", branchToSplit.Name())
	}

	pop, err := stashAndCommitRemaining(ctx, eng, guard, kind, defaultCommitMessage)
	if err != nil {
		return "", err
	}

	originalSHA, err := eng.GetCommitSHA(ctx, branchToSplit.Name(), 0)
	if err != nil {
		return "", fmt.Errorf("failed to get original commit SHA: %w", err)
	}

	if err := eng.UpdateBranchRef(ctx, branchToSplit.Name(), "HEAD"); err != nil {
		return "", fmt.Errorf("failed to update branch reference: %w", err)
	}

	guard.RestoreRefTo(originalSHA)

	if opts.Direction == DirectionAbove {
		err = split.createChild(ctx, guard, pop, existingChildren)
	} else {
		err = split.createParent(ctx, guard, pop, parentBranchName)
	}
	if err != nil {
		return "", err
	}
	return newBranchName, nil
}

type fileSplit struct {
	eng      changeSplitEngine
	original engine.Branch
	name     string
	message  string
	stackID  string
}

func (s fileSplit) track(ctx context.Context, branch engine.Branch, parent, role string) error {
	if err := s.eng.TrackBranch(ctx, s.name, parent); err != nil {
		return fmt.Errorf("failed to track %s: %w", role, err)
	}
	if s.stackID != "" {
		if err := s.eng.SetStackID(ctx, engine.BranchesOf(branch), s.stackID); err != nil {
			return fmt.Errorf("failed to preserve stack ID: %w", err)
		}
	}
	return nil
}

func (s fileSplit) createParent(ctx context.Context, guard *actions.RewriteGuard, pop func() error, parentBranchName string) error {
	if err := s.eng.ResetHard(ctx, parentBranchName); err != nil {
		return fmt.Errorf("failed to reset to original parent: %w", err)
	}

	if err := pop(); err != nil {
		// Leave the conflicted state in place for manual recovery.
		guard.Release()
		return err
	}

	if err := s.eng.StageAll(ctx); err != nil {
		// Changes are in the working tree after stash pop, not staged
		return fmt.Errorf("failed to stage parent branch changes: %w; changes are in working tree", err)
	}

	if err := s.eng.Commit(ctx, git.CommitOptions{
		Message:  s.message,
		NoVerify: true,
	}); err != nil {
		return fmt.Errorf("failed to commit parent branch changes: %w", err)
	}

	if err := s.eng.CreateBranch(ctx, s.name, "HEAD"); err != nil {
		return fmt.Errorf("failed to create parent branch: %w", err)
	}

	newBranch := s.eng.GetBranch(s.name)
	if err := s.track(ctx, newBranch, parentBranchName, "parent branch"); err != nil {
		return err
	}

	if err := s.eng.SetParent(ctx, s.original, newBranch, engine.DivergenceRecompute); err != nil {
		return fmt.Errorf("failed to update parent of %s: %w", s.original.Name(), err)
	}

	// The split is recorded; do not roll it back if the final checkout fails.
	guard.Release()

	if err := s.eng.CheckoutBranch(ctx, s.original); err != nil {
		return fmt.Errorf("failed to checkout original branch: %w", err)
	}

	return nil
}

func (s fileSplit) createChild(ctx context.Context, guard *actions.RewriteGuard, pop func() error, existingChildren engine.BranchNames) error {
	if err := s.eng.CheckoutBranch(ctx, s.original); err != nil {
		return fmt.Errorf("failed to checkout branch: %w", err)
	}

	if err := s.eng.CreateBranch(ctx, s.name, "HEAD"); err != nil {
		return fmt.Errorf("failed to create child branch: %w", err)
	}

	// Delete the partially created child branch on restore
	cleanupCtx := context.WithoutCancel(ctx)
	cleanupChildBranch := func() {
		_ = s.eng.DeleteBranch(cleanupCtx, s.eng.GetBranch(s.name))
	}
	guard.OnRestore(cleanupChildBranch)

	childBranch := s.eng.GetBranch(s.name)
	if err := s.eng.CheckoutBranch(ctx, childBranch); err != nil {
		return fmt.Errorf("failed to checkout child branch: %w", err)
	}

	if err := pop(); err != nil {
		// Leave the stash for manual recovery rather than rolling back.
		guard.Release()
		cleanupChildBranch()
		_ = s.eng.CheckoutBranch(cleanupCtx, s.original)
		return err
	}

	// The extracted changes are now in the child's working tree; from here,
	// failures leave that state in place with recovery instructions.
	guard.Release()

	if err := commitExtractedChanges(ctx, s.eng, s.message); err != nil {
		return err
	}
	if err := s.track(ctx, childBranch, s.original.Name(), "child branch"); err != nil {
		return err
	}

	// Re-parent existing children to the new child branch, preserving divergence
	// points so children don't carry the split-out changes.
	if err := s.eng.ReparentBranchesToParents(ctx, engine.MovesTo(existingChildren, childBranch.Name()), engine.ReparentOpts{}); err != nil {
		return fmt.Errorf("failed to reparent children: %w", err)
	}

	return nil
}

func (s fileSplit) createSibling(ctx context.Context, parentBranch engine.Branch, hunks []git.Hunk) error {
	if err := s.eng.CheckoutBranch(ctx, parentBranch); err != nil {
		return fmt.Errorf("failed to checkout parent branch: %w", err)
	}

	cleanupCtx := context.WithoutCancel(ctx)
	newBranch := s.eng.GetBranch(s.name)
	if err := s.eng.CreateAndCheckoutBranch(ctx, newBranch); err != nil {
		_ = s.eng.CheckoutBranch(cleanupCtx, s.original)
		return fmt.Errorf("failed to create branch: %w", err)
	}

	// On any subsequent failure, delete the partially-created branch and restore the original.
	var succeeded bool
	defer func() {
		if !succeeded {
			_ = s.eng.DeleteBranch(cleanupCtx, newBranch)
			_ = s.eng.CheckoutBranch(cleanupCtx, s.original)
		}
	}()

	if err := s.eng.StageHunks(ctx, hunks); err != nil {
		return fmt.Errorf("failed to stage hunks: %w", err)
	}

	hasStaged, err := s.eng.HasStagedChanges(ctx)
	if err != nil {
		return fmt.Errorf("failed to check staged changes: %w", err)
	}
	if !hasStaged {
		return errors.New("no changes staged")
	}

	if err := s.eng.Commit(ctx, git.CommitOptions{
		Message:  s.message,
		NoVerify: true,
	}); err != nil {
		return fmt.Errorf("failed to commit: %w", err)
	}

	if err := s.track(ctx, newBranch, parentBranch.Name(), "branch"); err != nil {
		return err
	}

	succeeded = true
	if err := s.eng.CheckoutBranch(ctx, s.original); err != nil {
		return fmt.Errorf("failed to checkout original branch: %w", err)
	}

	return nil
}

// filterHunksByFiles filters hunks to only those affecting the specified files.
func filterHunksByFiles(hunks []git.Hunk, files []string) []git.Hunk {
	// Create a map for O(1) lookup
	fileSet := xslices.Set(files)

	var filtered []git.Hunk
	for _, h := range hunks {
		if fileSet[h.File] {
			filtered = append(filtered, h)
		}
	}
	return filtered
}

// promptForFiles shows an interactive file selector for split --by-file
func promptForFiles(ctx context.Context, prompter handlerBase.MultiSelector, branchToSplit engine.Branch, eng changeSplitEngine, splog output.Output, asSibling bool, direction Direction) ([]string, error) {
	if !term.IsInteractive() {
		return nil, errors.New("file selection must be specified via pathspecs in non-interactive mode")
	}
	// Get the parent branch to compare against
	parentBranchName := branchToSplit.ParentOrTrunk()

	// Get merge base between branch and parent
	mergeBase, err := eng.GetMergeBase(ctx, branchToSplit.Name(), parentBranchName)
	if err != nil {
		return nil, fmt.Errorf("failed to get merge base: %w", err)
	}

	// Get list of changed files
	changedFiles, err := eng.GetChangedFiles(ctx, git.RevRange{Base: mergeBase, Head: branchToSplit.Name()})
	if err != nil {
		return nil, fmt.Errorf("failed to get changed files: %w", err)
	}

	if len(changedFiles) == 0 {
		return nil, fmt.Errorf("no files changed in branch %s", branchToSplit.Name())
	}

	if len(changedFiles) == 1 {
		return nil, errors.New("only one file changed in branch - use --by-hunk to split by individual changes")
	}

	// Show instructions based on mode
	splog.Info("Splitting %s by file.", output.CurrentBranch(branchToSplit.Name()))
	switch {
	case asSibling:
		splog.Info("Select the files to extract to a new sibling branch.")
		splog.Info("The original branch will remain unchanged.")
	case direction == DirectionAbove:
		splog.Info("Select the files to extract to a new child branch.")
		splog.Info("The remaining files will stay on %s.", output.CurrentBranch(branchToSplit.Name()))
	default:
		splog.Info("Select the files to extract to a new parent branch.")
		splog.Info("The remaining files will stay on %s.", output.CurrentBranch(branchToSplit.Name()))
	}
	splog.Info("")

	// Prompt for file selection
	selectedFiles, err := prompter.MultiSelect("Select files to extract:", changedFiles)
	if err != nil {
		return nil, err
	}

	// Validate that not all files were selected (only in default mode where files are removed)
	if !asSibling && len(selectedFiles) == len(changedFiles) {
		return nil, errors.New("cannot extract all files - at least one must remain on the original branch; use --as-sibling to extract without modifying the original branch")
	}

	return selectedFiles, nil
}
