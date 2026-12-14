// Package split provides functionality for splitting stacked branches.
package split

import (
	"context"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/errors"
)

// Style specifies the split mode
type Style string

// splitSuffix is appended to a branch name when generating a default split branch name.
const splitSuffix = "_split"

const (
	// StyleCommit splits by selecting commit points
	StyleCommit Style = "commit"
	// StyleHunk splits by interactively staging hunks
	StyleHunk Style = "hunk"
	// StyleFile splits by extracting specified files
	StyleFile Style = "file"
)

// HunkSelector selects the hunk-picking UI for split.
type HunkSelector string

const (
	// HunkSelectorTUI uses the built-in TUI hunk selector.
	HunkSelectorTUI HunkSelector = "tui"
	// HunkSelectorGit uses git add -p.
	HunkSelectorGit HunkSelector = "git"
)

// Options contains options for the split command
type Options struct {
	Style         Style
	Direction     Direction
	Pathspecs     []string
	BranchPattern config.BranchPattern
	// AsSibling creates split branches as siblings on the same parent instead
	// of creating a linear chain. When true:
	// - StyleFile: Creates sibling branch, original branch unchanged
	// - StyleCommit: All split branches are siblings on the same parent
	// - StyleHunk: All split branches are siblings on the same parent
	AsSibling bool
	// Name specifies a custom name for the split branch (file split only).
	// If empty, auto-generates as "{original}_split".
	Name string
	// Message specifies the commit message for the split operation.
	// Only applies to StyleFile (other styles use existing commit messages).
	Message string
	// UseWizard enables the new wizard-based interactive flow.
	// When true, the wizard will guide through type/direction selection.
	UseWizard bool
	// HunkSelector specifies which hunk selection method to use.
	// Only applies to StyleHunk.
	HunkSelector HunkSelector
	// PatchFile specifies a patch file for non-interactive hunk selection.
	// If set, hunks in the patch are staged directly without prompting.
	// Use "-" to read from stdin.
	PatchFile string
	// DryRun shows what would happen without executing the split.
	// When true, the split logic runs but no branches are created or modified.
	DryRun bool
}

// Result contains the result of a split operation
type Result struct {
	BranchNames  []string // From oldest to newest
	BranchPoints []int    // Commit indices (0 = HEAD, 1 = HEAD~1, etc.)
}

// Engine lists the engine methods split calls across its modes.
type Engine interface {
	actions.OwnershipEngine
	changeSplitEngine
	splitByCommitEngine
	config.UserNamer
	TakeSnapshot(ctx context.Context, opts engine.SnapshotOptions) error
}

// Deps are the collaborators split needs. Adapters build them from their own
// runtime state; the action never sees bootstrap types.
type Deps struct {
	Engine Engine
	actions.MutationDeps
	// Prompts asks the generic questions (pick files, commits, names).
	Prompts handler.Prompter
}

// Action performs the split operation
func Action(ctx context.Context, deps Deps, opts Options, handler Handler) error {
	eng, out := deps.Engine, deps.Out

	// Use null handler if none provided
	if handler == nil {
		handler = &NullHandler{}
	}
	defer handler.Cleanup()

	// If wizard mode is requested and handler supports interactive prompts, use wizard flow
	if opts.UseWizard {
		if interactiveHandler, ok := handler.(InteractiveHandler); ok && interactiveHandler.IsInteractive() {
			return RunWizard(ctx, deps, interactiveHandler, WizardOptions{
				Style:         opts.Style,
				Direction:     opts.Direction,
				HunkSelector:  opts.HunkSelector,
				BranchPattern: opts.BranchPattern,
			})
		}
		// Fall back to standard flow if handler doesn't support interactive
	}

	currentBranch, err := prepareSplit(ctx, deps)
	if err != nil {
		return err
	}

	// Determine style
	style := opts.Style
	if style == "" {
		// Check if there's more than one commit
		commits, err := currentBranch.CommitIDs(ctx)
		if err != nil {
			return fmt.Errorf("failed to get commits: %w", err)
		}

		if len(commits) > 1 {
			// Need interactive prompt to choose split type
			interactiveHandler, isInteractive := handler.(InteractiveHandler)
			if !isInteractive || !interactiveHandler.IsInteractive() {
				return errors.New("split style must be specified in non-interactive mode (use --by-commit, --by-hunk, or --by-file)")
			}

			// Build type choices based on commit count
			availableTypes := buildTypeChoices(true)
			selectedStyle, err := interactiveHandler.PromptSplitType(ctx, availableTypes)
			if err != nil {
				return err
			}
			style = selectedStyle
		} else {
			// Only one commit, default to hunk
			style = StyleHunk
		}
	}

	// Start handler with branch info and style
	handler.Start(currentBranch.Name(), style)

	// Take snapshot before any modifications
	snapshotArgs := []string{string(style)}
	if style == StyleFile && len(opts.Pathspecs) > 0 {
		snapshotArgs = append(snapshotArgs, opts.Pathspecs...)
	}

	if err := snapshotSplit(ctx, eng, snapshotArgs); err != nil {
		return err
	}

	// Perform the split
	var result *Result
	switch style {
	case StyleCommit:
		result, err = splitByCommit(ctx, deps, currentBranch.Name(), eng, out, opts.BranchPattern)
	case StyleHunk:
		// Use provided direction or default to below
		direction := opts.Direction
		if direction == "" {
			direction = DirectionBelow
		}

		// Hunk options for the split
		hunkOpts := hunkOptions{
			useGitAddP: opts.HunkSelector == HunkSelectorGit,
			patchFile:  opts.PatchFile,
			name:       opts.Name,
			message:    opts.Message,
		}

		// If patch file is provided, we can run non-interactively
		if opts.PatchFile != "" {
			return splitByHunkWithHandler(ctx, deps, *currentBranch, eng, out, nil, direction, hunkOpts)
		}

		// Interactive hunk split requires an interactive handler
		interactiveHandler, isInteractive := handler.(InteractiveHandler)
		if !isInteractive || !interactiveHandler.IsInteractive() {
			return errors.New("hunk split requires interactive mode")
		}
		return splitByHunkWithHandler(ctx, deps, *currentBranch, eng, out, interactiveHandler, direction, hunkOpts)
	case StyleFile:
		pathspecs := opts.Pathspecs
		// If no pathspecs provided, prompt interactively
		if len(pathspecs) == 0 {
			pathspecs, err = promptForFiles(ctx, deps.Prompts, *currentBranch, eng, out, opts.AsSibling, opts.Direction)
			if err != nil {
				return err
			}
			if len(pathspecs) == 0 {
				return errors.New("no files selected")
			}
		}
		// splitByFile handles everything internally (creating branches, tracking, etc.)
		// and updates the parent relationship (unless AsSibling is true)
		newBranchName, err := splitByFile(ctx, *currentBranch, pathspecs, eng, splitByFileOptions{
			AsSibling: opts.AsSibling,
			Direction: opts.Direction,
			Name:      opts.Name,
			Message:   opts.Message,
			DryRun:    opts.DryRun,
		})
		if err != nil {
			return err
		}

		// Dry-run mode: show preview and exit
		if opts.DryRun {
			out.Info("Dry Run - Split Preview")
			out.Info("========================")
			out.Info("Current branch: %s", currentBranch.Name())
			switch {
			case opts.Direction == DirectionAbove:
				out.Info("New child branch: %s", newBranchName)
				out.Info("Direction: above (extract to child)")
			case opts.AsSibling:
				out.Info("New sibling branch: %s", newBranchName)
				out.Info("Direction: sibling (original unchanged)")
			default:
				out.Info("New parent branch: %s", newBranchName)
				out.Info("Direction: below (extract to parent)")
			}
			out.Info("")
			out.Info("Files to extract:")
			for _, p := range pathspecs {
				out.Info("  %s", p)
			}
			out.Info("")
			out.Info("Run without --dry-run to execute.")
			return nil
		}

		return finishFileSplit(ctx, deps, handler, *currentBranch, opts.Direction, newBranchName)
	default:
		return fmt.Errorf("unknown split style: %s", style)
	}

	if err != nil {
		return err
	}

	// Get upstack branches (children)
	upstackRng := engine.StackRangeUpstack(engine.ExcludeCurrentBranch)
	upstackGraph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	upstackBranches := upstackGraph.Range(*currentBranch, upstackRng)

	// Apply the split
	if err := eng.ApplySplitToCommits(ctx, engine.ApplySplitOptions{
		BranchToSplit: currentBranch.Name(),
		BranchNames:   result.BranchNames,
		BranchPoints:  result.BranchPoints,
		AsSibling:     opts.AsSibling,
	}); err != nil {
		// Restore to original branch to avoid leaving user in detached HEAD
		return actions.NewRewriteGuard(eng, *currentBranch).Restore(ctx, fmt.Errorf("failed to apply split: %w", err))
	}

	// Restack upstack branches
	if len(upstackBranches) > 0 {
		if err := deps.Restack.Restack(ctx, upstackBranches); err != nil {
			return fmt.Errorf("failed to restack upstack branches: %w", err)
		}
	}

	handler.Complete(ActionResult{
		OriginalBranch: currentBranch.Name(),
		NewBranches:    result.BranchNames,
		Style:          style,
	})
	return nil
}

// prepareSplit checks ownership before either entry point can track, prompt or snapshot.
func prepareSplit(ctx context.Context, deps Deps) (*engine.Branch, error) {
	eng := deps.Engine
	currentBranch := eng.CurrentBranch(ctx)
	if currentBranch == nil {
		return nil, errors.ErrNotOnBranch
	}

	if err := currentBranch.EnsureCanModify(); err != nil {
		return nil, err
	}
	if err := actions.EnsureCanModify(ctx, deps.Engine, deps.Here, *currentBranch); err != nil {
		return nil, err
	}

	// Check for uncommitted tracked changes
	hasUnstaged, err := eng.HasUnstagedChanges(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to check unstaged changes: %w", err)
	}
	if hasUnstaged {
		return nil, errors.New("cannot split: you have uncommitted tracked changes")
	}

	// Ensure branch is tracked
	currentBranchObj := eng.GetBranch(currentBranch.Name())
	if !currentBranchObj.IsTracked() {
		// Auto-track the branch
		parentName := currentBranch.ParentOrTrunk()
		if err := eng.TrackBranch(ctx, currentBranch.Name(), parentName); err != nil {
			return nil, fmt.Errorf("failed to track branch: %w", err)
		}
	}

	return currentBranch, nil
}

func snapshotSplit(ctx context.Context, eng Engine, snapshotArgs []string) error {
	if err := eng.TakeSnapshot(ctx, engine.SnapshotOptions{
		Command: "split",
		// split stages and commits whatever is in the working tree as it
		// rebuilds the branch (git add -A), untracked files included, so
		// uncommitted changes are its input too.
		Capture: engine.WorktreeCaptureUntracked,
		Args:    snapshotArgs,
	}); err != nil {
		return fmt.Errorf("failed to take snapshot: %w", err)
	}
	return nil
}

func originalCommitMessage(ctx context.Context, branch engine.Branch) (string, error) {
	commits, err := branch.AllCommits(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get commit messages: %w", err)
	}
	return strings.Join(commits.Messages(), "\n\n"), nil
}

// Splitting above reparents the existing children during the split.
func finishFileSplit(ctx context.Context, deps Deps, handler Handler, branch engine.Branch, direction Direction, newBranchName string) error {
	if direction != DirectionAbove {
		graph := deps.Engine.Graph(ctx, engine.SortStrategyAlphabetical)
		upstack := graph.Upstack(branch, engine.ExcludeCurrentBranch)
		if len(upstack) > 0 {
			if err := deps.Restack.Restack(ctx, upstack); err != nil {
				return fmt.Errorf("failed to restack upstack branches: %w", err)
			}
		}
	}
	handler.Complete(ActionResult{OriginalBranch: branch.Name(), NewBranches: []string{newBranchName}, Style: StyleFile})
	return nil
}
