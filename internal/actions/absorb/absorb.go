// Package absorb provides functionality for absorbing staged changes into commits downstack.
package absorb

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/actions/restack"
	"github.com/getstackit/stackit/internal/actions/validation"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

const unknown = "unknown"

// Options contains options for the absorb command
type Options struct {
	Review  bool
	Into    string
	All     bool
	DryRun  bool
	Force   bool
	Patch   bool
	JSON    bool // Output machine-readable JSON summary
	Restack RestackMode
}

// Deps are the collaborators absorb needs. Adapters build them from their own
// runtime state; the action never sees bootstrap types. Absorb drives a broad
// slice of the engine (hunk parsing, stashes, cherry-picks, restacks), so it
// takes the full engine rather than a narrow interface.
type Deps struct {
	Engine engine.Engine
	Stdout *os.File // Identify redirected output before stashing untracked files.
	actions.MutationDeps
}

// Action performs the absorb operation
func Action(ctx context.Context, deps Deps, opts Options, confirm handler.Confirmer) (resultErr error) {
	eng, out := deps.Engine, deps.Out

	// Validate preconditions
	if err := validation.AbsorbChain(ctx, eng, "absorb into").Validate(); err != nil {
		return err
	}
	currentBranch := eng.CurrentBranch(ctx)
	if err := actions.EnsureCanModify(ctx, eng, deps.Here, *currentBranch); err != nil {
		return err
	}
	opts.Restack = NormalizeRestackMode(opts.Restack)
	if err := opts.Restack.Validate(); err != nil {
		return err
	}

	// JSON has no terminal prompts. Without --force it is a preview.
	if opts.JSON && !opts.Force {
		opts.DryRun = true
	}
	if opts.JSON && opts.Patch && !opts.All {
		return errors.New("--patch requires terminal output and cannot be used with --json")
	}
	reviewer, canReview := confirm.(Reviewer)
	if opts.Review && (!canReview || opts.Force || opts.JSON || opts.Into != "") {
		return errors.New("--review needs an interactive terminal and cannot be combined with --force, --json or --into")
	}
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	// Downstack is root-first. Search the contiguous path from the tip so an
	// older scope boundary never hides a nearer, eligible parent.
	downstackBranches := graph.Downstack(*currentBranch, engine.IncludeCurrentBranch)
	slices.Reverse(downstackBranches)
	currentScope := currentBranch.Scope()
	if currentScope.IsDefined() {
		for i, branch := range downstackBranches {
			if !branch.Scope().Equal(currentScope) {
				downstackBranches = downstackBranches[:i]
				break
			}
		}
	}

	commitsByBranch := eng.ReadBranchCommitNodes(ctx, downstackBranches)
	var commits []git.CommitNode
	var destinations []Destination
	commitBranches := make(engine.CommitBranchMap)
	for _, branch := range downstackBranches {
		history, err := commitsByBranch.Get(branch.Name())
		if err != nil {
			return fmt.Errorf("failed to get commits for branch %s: %w", branch.Name(), err)
		}
		if len(history) > 0 && branch.EnsureCanModify() == nil {
			destinations = append(destinations, Destination{Branch: branch.Name(), SHA: history[0].SHA})
		}
		for _, commit := range history {
			commitBranches[commit.SHA] = branch.Name()
			commits = append(commits, commit)
		}
	}
	matcher := targetMatcher{eng: eng, commits: commits}

	var explicit string
	if opts.Into != "" {
		for _, target := range destinations {
			if target.Branch == opts.Into {
				explicit = target.SHA
				break
			}
		}
		if explicit == "" {
			return fmt.Errorf("cannot absorb into %q. Choose the current branch or a modifiable ancestor in scope with a commit to amend", opts.Into)
		}
	}

	stagingOpts := git.StagingOptions{Update: opts.All, Patch: opts.Patch && !opts.All}
	var hunks []git.Hunk
	var err error
	if opts.DryRun {
		hunks, err = eng.PreviewStagedHunks(ctx, stagingOpts)
	} else {
		deps.Snapshots.Take(ctx, actions.NewSnapshot("absorb",
			actions.WithFlag(opts.All, "--all"),
			actions.WithFlagValue("--into", opts.Into),
			actions.WithFlag(opts.Force, "--force"),
			actions.WithFlag(opts.Patch, "--patch"),
			actions.WithFlagValue("--restack", string(opts.Restack)),
			actions.WithWorktreeCapture(engine.WorktreeCaptureTracked),
		))
		if err := eng.StageChanges(ctx, stagingOpts); err != nil {
			return err
		}
		hunks, err = eng.ParseStagedHunks(ctx)
	}
	if err != nil {
		return fmt.Errorf("failed to read staged changes: %w", err)
	}

	proposals, err := matcher.propose(ctx, hunks, explicit)
	if err != nil {
		return err
	}
	if canReview && !opts.Force && opts.Into == "" && !opts.JSON {
		if err := reviewTargets(reviewer, proposals, destinations, commitBranches, opts.Review, !opts.DryRun); err != nil {
			return err
		}
	}
	selected := make(engine.CommitBranchMap)
	var absorbedTargets []git.HunkTarget
	var unabsorbedHunks []Unabsorbable
	hunksByBranch := make(map[string]map[string][]git.Hunk)
	for _, proposal := range proposals {
		if proposal.SHA == "" {
			unabsorbedHunks = append(unabsorbedHunks, Unabsorbable{Hunk: proposal.Hunk, Reason: proposal.Reason})
			continue
		}
		target := git.HunkTarget{Hunk: proposal.Hunk, CommitSHA: proposal.SHA}
		branchName := commitBranches[target.CommitSHA]
		if branchName == "" {
			return fmt.Errorf("unknown absorb target %s", target.CommitSHA)
		}
		selected[target.CommitSHA] = branchName
		if hunksByBranch[branchName] == nil {
			hunksByBranch[branchName] = make(map[string][]git.Hunk)
		}
		hunksByBranch[branchName][target.CommitSHA] = append(hunksByBranch[branchName][target.CommitSHA], target.Hunk)
		absorbedTargets = append(absorbedTargets, target)
	}

	// Check if any target branches are locked or frozen
	for branchName := range hunksByBranch {
		branch := eng.GetBranch(branchName)
		if err := branch.EnsureCanModify(); err != nil {
			return err
		}
	}

	// Keep display ownership separate from the downstack rewrite destinations.
	owners := eng.PreviewCommitOwners(ctx, selected, commitsByBranch)
	var outputPath string
	// Resolve the original SHAs and untracked paths before stashing or
	// rewriting. Emit once, after deferred worktree recovery succeeds.
	if opts.JSON {
		newFiles, err := eng.GetUntrackedFiles(ctx)
		if err != nil {
			return err
		}
		// A stash would unlink the shell's open output file and restore a
		// different inode. Keep that file in place and out of the plan.
		if deps.Stdout != nil {
			if dst, err := deps.Stdout.Stat(); err == nil && dst.Mode().IsRegular() {
				for i, name := range newFiles {
					info, err := os.Lstat(filepath.Join(eng.RepoRoot(), name))
					if err == nil && os.SameFile(dst, info) {
						outputPath = name
						newFiles = slices.Delete(newFiles, i, i+1)
						break
					}
				}
			}
		}
		plan, err := GeneratePlanJSON(ctx, currentBranch.Name(), absorbedTargets, unabsorbedHunks, newFiles, owners, eng)
		if err != nil {
			return err
		}
		defer func() {
			if resultErr == nil {
				deps.Out.Println(string(plan))
			}
		}()
		if opts.DryRun || len(hunksByBranch) == 0 {
			return nil
		}
		out = output.NewConsoleOutput(os.Stderr, false)
	}

	if len(hunksByBranch) == 0 {
		if len(unabsorbedHunks) > 0 {
			out.Warn("The following hunks could not be absorbed:")
			for _, unabsorbable := range unabsorbedHunks {
				hunk := unabsorbable.Hunk
				start, end := hunkLineRange(hunk)
				out.Info("  %s (lines %d-%d) [%s]", hunk.File, start, end, unabsorbable.Reason.Description())
			}
		} else {
			out.Info("Nothing to absorb.")
		}
		return nil
	}

	if !opts.JSON {
		flat := make(map[string][]git.Hunk)
		for _, branchHunks := range hunksByBranch {
			maps.Copy(flat, branchHunks)
		}
		heading := "Will absorb:"
		if opts.DryRun {
			heading = "Would absorb:"
		}
		printAbsorbPreview(ctx, heading, flat, unabsorbedHunks, owners, eng, out)
		if opts.DryRun {
			return nil
		}
	}

	// Prompt for confirmation if not --force
	if !opts.Force {
		if confirm == nil {
			out.Info("Non-interactive mode: skipping absorb (use --force to override)")
			return nil
		}
		confirmed, err := confirm.Confirm("Apply these changes to the commits?", true)
		if err != nil {
			return fmt.Errorf("confirmation canceled: %w", err)
		}
		if !confirmed {
			out.Info("Absorb canceled")
			return nil
		}
	}

	// Capture all three layers together. A staged-only stash is lossy when
	// the same lines also carry unstaged edits.
	saved, err := eng.SaveAbsorb(ctx, currentBranch.Name(), outputPath)
	if err != nil {
		return err
	}
	var applied git.Hunks
	defer func() {
		if err := eng.RestoreAbsorb(context.WithoutCancel(ctx), saved, applied); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("absorb recovery stash %s retained: %w", saved.SHA, err))
		}
	}()

	// Prepare in stack order against the reviewed histories. Only mark
	// hunks consumed once the engine has published all branch refs together.
	plans := make([]engine.AbsorbBranch, 0, len(hunksByBranch))
	modifiedBranches := make([]string, 0, len(hunksByBranch))
	for _, branch := range slices.Backward(downstackBranches) {
		if assigned := hunksByBranch[branch.Name()]; len(assigned) > 0 {
			history, err := commitsByBranch.Get(branch.Name())
			if err != nil {
				return err
			}
			plans = append(plans, engine.AbsorbBranch{Branch: branch, Commits: history, Hunks: assigned})
			modifiedBranches = append(modifiedBranches, branch.Name())
		}
	}
	if len(plans) != len(hunksByBranch) {
		return errors.New("absorb target outside the reviewed stack")
	}
	oldestModifiedBranch := modifiedBranches[0]
	published, err := eng.ApplyAbsorb(ctx, plans)
	if published {
		for _, target := range absorbedTargets {
			applied = append(applied, target.Hunk)
		}
	}
	if err != nil {
		return err
	}
	for _, plan := range plans {
		for commitSHA := range plan.Hunks {
			out.Info("Absorbed changes into commit %s in %s", commitSHA[:8], output.BranchName(plan.Branch.Name()))
		}
	}

	// Warn about unabsorbed hunks
	if len(unabsorbedHunks) > 0 {
		out.Warn("The following hunks could not be absorbed:")
		for _, unabsorbable := range unabsorbedHunks {
			hunk := unabsorbable.Hunk
			start, end := hunkLineRange(hunk)
			out.Info("  %s (lines %d-%d) [%s]", hunk.File, start, end, unabsorbable.Reason.Description())
		}
	}

	// Absorb rewrites history via raw git operations (cherry-pick + ref updates on
	// every modified branch), which engine doesn't observe through its own
	// mutation paths. Refresh reconciles cached ParentBranchRevision and branch
	// tips with the post-rewrite state on disk. Only the branches we applied
	// hunks to changed, so a scoped rebuild suffices — it invalidates the
	// metadata cache (so the follow-up restack reads fresh) without re-reading
	// every branch in the repo.
	if err := eng.RebuildBranches(modifiedBranches); err != nil {
		return fmt.Errorf("failed to refresh engine after absorb: %w", err)
	}

	// Restack branches according to mode
	if oldestModifiedBranch != "" {
		// Rebuild graph with fresh engine state
		graph = eng.Graph(ctx, engine.SortStrategyAlphabetical)
		upstackBranches := selectRestackBranches(graph, eng, opts.Restack, currentBranch.Name(), oldestModifiedBranch, currentScope)

		if len(upstackBranches) > 0 {
			// ConflictModeContinue, not EnterWorkflow: entering the conflict
			// workflow would return with the repo mid-rebase, and the deferred
			// stash restore would then pop stashes and apply patches onto a
			// conflicted worktree. Continue mode holds conflicted stacks back,
			// so absorb always finishes on a clean worktree; the user resolves
			// with 'stackit restack'.
			var conflicted, blocked []string
			if err := deps.Restack.RestackWithReport(ctx, upstackBranches, func(p restack.Progress) {
				switch p.Result {
				case engine.RestackDone:
					out.Info("Restacked %s on %s.",
						output.BranchName(p.Branch),
						output.BranchName(eng.GetBranch(p.Branch).ParentOrTrunk()))
				case engine.RestackConflict:
					conflicted = append(conflicted, p.Branch)
				case engine.RestackBlocked:
					blocked = append(blocked, p.Branch)
				}
			}, restack.ConflictContinue); err != nil {
				return fmt.Errorf("failed to restack upstack branches: %w", err)
			}
			if len(conflicted) > 0 {
				if len(blocked) > 0 {
					out.Warn("Absorbed changes are committed, but restacking %s hit conflicts; %d dependent %s left in place. Run 'stackit restack' to rebase and resolve.",
						strings.Join(conflicted, ", "), len(blocked), actions.Pluralize("branch", len(blocked)))
				} else {
					out.Warn("Absorbed changes are committed, but restacking %s hit conflicts. Run 'stackit restack' to rebase and resolve.",
						strings.Join(conflicted, ", "))
				}
			}
		}

		// Narrower modes can leave descendants of the rewritten commits on
		// stale parents with no visible signal; tell the user how to finish.
		if opts.Restack != RestackAll {
			allUpstack := selectRestackBranches(graph, eng, RestackAll, currentBranch.Name(), oldestModifiedBranch, currentScope)
			if skipped := len(allUpstack) - len(upstackBranches); skipped > 0 {
				out.Warn(
					"Skipped restacking %d %s above the rewritten commits; run 'stackit restack --upstack' to update them.",
					skipped,
					actions.Pluralize("branch", skipped),
				)
			}
		}
	}

	return nil
}
