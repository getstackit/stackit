package stack

import (
	"fmt"
	"strings"
	"time"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/restack"
	syncAction "github.com/getstackit/stackit/internal/actions/sync"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/git"
	syncComponent "github.com/getstackit/stackit/internal/tui/components/sync"
	"github.com/getstackit/stackit/internal/tui/style"
)

func syncPR(number *git.PRNumber) string {
	if number == nil {
		return ""
	}
	return style.ColorDim(fmt.Sprintf(" · #%d", *number))
}

func (h *InteractiveSyncHandler) parentChange(oldParent, newParent string) string {
	return "reparented from " + h.displayName(oldParent) + " to " + h.displayName(newParent)
}

func (h *InteractiveSyncHandler) compactEvent(e syncAction.Event) {
	row := syncComponent.PhaseDetailMsg{
		Phase: syncComponent.Phase(e.Phase), Branch: h.displayName(e.Branch),
		IsCurrent: e.Branch == h.currentBranch,
	}
	switch e.Phase {
	case syncAction.PhaseGitHub:
		// Metadata batches are live activity only. Clear the live detail on completion.
		switch e.Type {
		case syncAction.EventProgress:
			h.runner.Send(syncComponent.PhaseDetailMsg{Phase: row.Phase, Mark: syncComponent.MarkInProgress, Message: e.Message})
		case syncAction.EventCompleted:
			h.runner.Send(syncComponent.PhaseCompleteMsg{Phase: row.Phase})
		}
		return
	case syncAction.PhaseTrunk, syncAction.PhaseBranches:
		switch {
		case e.HeldBy != "":
			row.Message, row.Mark = "held · "+e.HeldBy, syncComponent.MarkWarn
		case e.Type == syncAction.EventSkipped:
			row.Branch, row.Mark = e.Branch, syncComponent.MarkWarn
			if e.Error != nil {
				row.Message = "update failed · " + e.Error.Error()
			} else if e.Conflict {
				row.Message = "diverged from remote"
			}
		case e.Type == syncAction.EventCompleted && e.NewRevision != "":
			row.Message = "synced"
			if e.Phase == syncAction.PhaseTrunk {
				row.Message = "updated " + style.ColorDim("→ "+e.NewRevision)
			}
		}
	case syncAction.PhaseClean:
		if e.Type != syncAction.EventCompleted {
			return
		}
		if e.Reparented {
			h.names.Observe(e.OldParent, e.NewParent)
			row.Branch = h.displayName(e.Branch)
			row.Message = h.parentChange(e.OldParent, e.NewParent)
		} else {
			row.Branch = e.Branch
			row.Message = "deleted" + syncPR(e.PRNumber)
			if e.Message != "" {
				row.Message += style.ColorDim(" · " + e.Message)
			}
		}
	}
	if row.Branch != "" && row.Message != "" {
		h.runner.Send(row)
	}
}

func (h *InteractiveSyncHandler) compactRestack(e actions.RestackBranchEvent) {
	row := syncComponent.PhaseDetailMsg{
		Phase: syncComponent.PhaseRestack, Branch: h.displayName(e.Branch),
		IsCurrent: e.IsCurrent || e.Branch == h.currentBranch,
	}
	if e.Reparented {
		row.Message = h.parentChange(e.OldParent, e.NewParent)
		h.runner.Send(row)
	}
	pr := syncPR(e.PRNumber)
	switch {
	case e.Result == actions.RestackDone:
		row.Message = "restacked"
		if e.Parent != "" {
			row.Message += " onto " + h.displayName(e.Parent)
		}
		if e.RerereResolvedCount > 0 {
			row.Message += " · " + restack.FormatRerereResolved(e.RerereResolvedCount)
		} else {
			row.Short = "restacked" + pr
		}
	case e.Result == actions.RestackConflict:
		row.Message, row.Mark = "restack conflict", syncComponent.MarkWarn
	case e.Result == actions.RestackBlocked && e.BlockedByError:
		row.Message, row.Mark = "blocked by restack error", syncComponent.MarkWarn
	case e.Result == actions.RestackBlocked:
		row.Message, row.Mark = "blocked by conflict in stack", syncComponent.MarkWarn
	case e.HeldBy != "":
		row.Message, row.Mark = "held · "+e.HeldBy, syncComponent.MarkWarn
	case e.LockReason.IsLocked():
		row.Message = fmt.Sprintf("locked · %s", e.LockReason)
	case e.Frozen:
		row.Message = "frozen"
	default:
		return
	}
	row.Message += pr
	h.runner.Send(row)
}

func compactSyncSummary(s syncAction.Summary, elapsed time.Duration) string {
	title := style.MarkSuccess() + " Synced"
	switch {
	case s.Failed:
		title = style.ColorRed("✗ Sync failed")
	case s.Incomplete():
		title = style.MarkWarning() + " Sync incomplete"
	case s.UpToDate:
		title = style.MarkSuccess() + " Everything is up to date"
	}

	parts := []string{title}
	add := func(n int, label string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, label))
		}
	}
	var hints []string
	diverged := 0
	for _, issue := range s.RemoteIssues {
		if issue.Err == nil {
			diverged++
			hints = append(hints, "Compare "+issue.Branch+" with its remote")
		} else {
			hints = append(hints, "Check the update error for "+issue.Branch+" and retry st sync")
		}
	}
	add(len(s.HeldBranches), "held")
	add(diverged, "diverged")
	add(len(s.RemoteIssues)-diverged, "failed to update")
	conflicts := max(s.BranchesSkipped, len(s.ConflictBranches))
	add(conflicts, actions.Pluralize("conflict", conflicts))
	add(s.BranchesBlocked, "blocked")
	add(len(s.SkippedStacks), actions.Pluralize("stack", len(s.SkippedStacks))+" skipped (dirty worktree)")
	updated := s.BranchesSynced
	if s.TrunkUpdated {
		updated++
	}
	add(updated, "updated")
	add(s.BranchesRestacked, "restacked")
	add(s.BranchesReparented, "reparented")
	add(s.BranchesDeleted, "deleted")
	add(s.WorktreesCleaned, actions.Pluralize("worktree", s.WorktreesCleaned)+" cleaned")
	line := strings.Join(parts, " · ") + style.ColorDim(fmt.Sprintf(" (%.1fs)", elapsed.Seconds()))
	if holds := common.WorktreeHints(s.WorktreeHolds, "st sync", "  "); holds != "" {
		hints = append(hints, strings.TrimPrefix(holds, "\n  "))
	}
	for _, name := range s.ConflictBranches {
		hints = append(hints, common.FormatRestackCommand(name))
	}
	if len(hints) > 0 {
		line += "\n\n  " + strings.Join(hints, "\n  ")
	}
	return line
}
