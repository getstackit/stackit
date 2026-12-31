package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/worktree/session"
)

// ListOptions contains options for the list action
type ListOptions struct {
	Archived       bool
	Scope          string
	Abandoned      bool
	NeedsAttention bool
	Selector       WorktreeSelector
}

// WorktreeSelector identifies a managed worktree by either its display name or
// hidden anchor branch. It keeps user-facing selectors distinct from branch
// names used for stack graph operations.
type WorktreeSelector string

func (s WorktreeSelector) String() string { return string(s) }

// WorktreePath is the engine-level identity of a managed checkout.
type WorktreePath = engine.WorktreePath

type RegistrationState string

const (
	RegistrationStateOK      RegistrationState = "ok"
	RegistrationStateLegacy  RegistrationState = "legacy"
	RegistrationStateInvalid RegistrationState = "invalid"
)

// WorktreePresence describes whether the registered directory still exists.
type WorktreePresence string

const (
	WorktreePresent WorktreePresence = "present"
	WorktreeMissing WorktreePresence = "missing"
)

// WorktreeCheckout describes whether a managed worktree is the current one.
type WorktreeCheckout string

const (
	WorktreeCheckoutElsewhere WorktreeCheckout = "elsewhere"
	WorktreeCheckoutCurrent   WorktreeCheckout = "current"
)

// WorktreeChanges describes the inspected state of the worktree directory.
type WorktreeChanges string

const (
	WorktreeChangesClean WorktreeChanges = "clean"
	WorktreeChangesDirty WorktreeChanges = "dirty"
)

// LifecycleCapability describes whether a lifecycle operation is structurally
// available. Uncommitted changes are deliberately not represented here: their
// handling is an explicit RemovalPolicy chosen by the caller.
type LifecycleCapability string

const (
	LifecycleAllowed     LifecycleCapability = "allowed"
	LifecycleNeedsRepair LifecycleCapability = "needs_repair"
	LifecycleCurrent     LifecycleCapability = "current"
	LifecycleHasBranches LifecycleCapability = "has_branches"
	LifecycleSession     LifecycleCapability = "session_protected"
)

// WorktreeLifecycle is the inspected lifecycle state of a managed worktree.
// Keeping these dimensions typed makes a worktree's mutability explicit without
// requiring callers to infer it from a combination of booleans.
type WorktreeLifecycle struct {
	Registration RegistrationState   `json:"registration_state"`
	Presence     WorktreePresence    `json:"presence"`
	Checkout     WorktreeCheckout    `json:"checkout"`
	Changes      WorktreeChanges     `json:"changes"`
	Remove       LifecycleCapability `json:"remove"`
	Detach       LifecycleCapability `json:"detach"`
}

func (l WorktreeLifecycle) Exists() bool { return l.Presence == WorktreePresent }

func (l WorktreeLifecycle) NeedsRepair() bool { return l.Registration != RegistrationStateOK }

func (l WorktreeLifecycle) IsCurrent() bool { return l.Checkout == WorktreeCheckoutCurrent }

func (l WorktreeLifecycle) IsDirty() bool { return l.Changes == WorktreeChangesDirty }

func (l WorktreeLifecycle) CanRemove() bool { return l.Remove == LifecycleAllowed }

func (l WorktreeLifecycle) CanDetach() bool { return l.Detach == LifecycleAllowed }

// ListResult contains the results of listing worktrees
type ListResult struct {
	Worktrees     []Entry
	CurrentAnchor string // Anchor branch of the worktree we're currently in (if any)
	// OwnershipWarnings report branches whose physical checkout location does
	// not agree with Stackit's derived ownership model. They are warnings so
	// `worktree list` remains useful for diagnosing a damaged repository.
	OwnershipWarnings []string `json:"ownership_warnings,omitempty"`
}

// Entry represents a single managed worktree
type Entry struct {
	Dependency    *Dependency         `json:"dependency,omitempty"`
	Session       *session.Record     `json:"session,omitempty"`
	Name          engine.WorktreeName `json:"name"`          // User-provided name
	AnchorBranch  string              `json:"anchor_branch"` // Registered anchor branch name
	Path          WorktreePath        `json:"path"`
	StackSize     int                 `json:"stack_size"`               // Number of real branches in the stack
	CurrentBranch string              `json:"current_branch,omitempty"` // Branch currently checked out in this worktree
	RootBranches  []string            `json:"root_branches,omitempty"`  // Real stack roots visible to the user
	Lifecycle     WorktreeLifecycle   `json:"lifecycle"`
	StatusMessage string              `json:"status_message,omitempty"` // Human-readable summary of current state
	registration  engine.WorktreeInfo
}

// MarshalJSON preserves the established flat lifecycle fields while exposing
// the typed lifecycle object to newer clients. The compatibility projection can
// be removed only in a deliberately versioned output change.
func (e Entry) MarshalJSON() ([]byte, error) {
	type entryJSON struct {
		Dependency        *Dependency         `json:"dependency,omitempty"`
		Session           *session.Record     `json:"session,omitempty"`
		Name              engine.WorktreeName `json:"name"`
		AnchorBranch      string              `json:"anchor_branch"`
		Path              WorktreePath        `json:"path"`
		Exists            bool                `json:"exists"`
		StackSize         int                 `json:"stack_size"`
		CurrentBranch     string              `json:"current_branch,omitempty"`
		IsDirty           bool                `json:"is_dirty"`
		RootBranches      []string            `json:"root_branches,omitempty"`
		RegistrationState RegistrationState   `json:"registration_state"`
		Lifecycle         WorktreeLifecycle   `json:"lifecycle"`
		StatusMessage     string              `json:"status_message,omitempty"`
		CanRemove         bool                `json:"can_remove"`
		CanDetach         bool                `json:"can_detach"`
		NeedsRepair       bool                `json:"needs_repair"`
		IsCurrent         bool                `json:"is_current,omitempty"`
	}

	return json.Marshal(entryJSON{
		Dependency:        e.Dependency,
		Session:           e.Session,
		Name:              e.Name,
		AnchorBranch:      e.AnchorBranch,
		Path:              e.Path,
		Exists:            e.Lifecycle.Exists(),
		StackSize:         e.StackSize,
		CurrentBranch:     e.CurrentBranch,
		IsDirty:           e.Lifecycle.IsDirty(),
		RootBranches:      e.RootBranches,
		RegistrationState: e.Lifecycle.Registration,
		Lifecycle:         e.Lifecycle,
		StatusMessage:     e.StatusMessage,
		CanRemove:         e.Lifecycle.CanRemove(),
		CanDetach:         e.Lifecycle.CanDetach(),
		NeedsRepair:       e.Lifecycle.NeedsRepair(),
		IsCurrent:         e.Lifecycle.IsCurrent(),
	})
}

// needsAttention is a session filter. A successful run can leave edits
// behind, and a clean stack of branches may already be ready for review.
func (e Entry) needsAttention() bool {
	if e.Session != nil && e.Session.State == session.Archived {
		return false
	}
	if e.Dependency != nil && e.Dependency.NeedsRestack {
		return true
	}
	if e.Session == nil {
		return false
	}
	switch e.Session.State {
	case session.Starting, session.Running:
		return false
	case session.Exited:
		return e.Lifecycle.IsDirty() || e.Session.ExitCode == nil || *e.Session.ExitCode != 0
	default:
		return true
	}
}

func (e Entry) Abandoned() bool {
	if e.Session == nil || !e.Lifecycle.Exists() {
		return false
	}
	unfinished := e.Lifecycle.IsDirty() || e.StackSize > 0
	return unfinished && (e.Session.State == session.Interrupted || e.Session.State == session.Failed || (e.Session.State == session.Exited && e.Session.ExitCode != nil && *e.Session.ExitCode != 0))
}

func (e Entry) displayName() string {
	if e.Name != "" {
		return e.Name.String()
	}
	return e.AnchorBranch
}

func (e Entry) primaryRootBranch() string {
	if len(e.RootBranches) == 0 {
		return ""
	}
	return e.RootBranches[0]
}

func (e Entry) removeRefusal(policy RemovalPolicy) string {
	switch e.Lifecycle.Remove {
	case LifecycleSession:
		return e.Session.RemovalBlocker()
	case LifecycleNeedsRepair:
		return fmt.Sprintf("managed worktree %s cannot be removed because %s; %s", output.BranchName(e.displayName()), output.Dim(e.StatusMessage), repairHint(&e))
	case LifecycleCurrent:
		return "cannot remove the current worktree; cd to the main repo first"
	case LifecycleHasBranches:
		return fmt.Sprintf("worktree %s has %d branch(es); use 'stackit worktree detach %s' to remove the worktree while keeping branches", output.BranchName(e.displayName()), e.StackSize, e.displayName())
	}
	if e.Lifecycle.Exists() && e.Lifecycle.IsDirty() && !policy.DiscardsChanges() {
		return "worktree has uncommitted changes; use --force to discard them"
	}
	return ""
}

func (e Entry) detachRefusal(policy RemovalPolicy) string {
	switch e.Lifecycle.Detach {
	case LifecycleSession:
		return e.Session.RemovalBlocker()
	case LifecycleNeedsRepair:
		return fmt.Sprintf("managed worktree %s cannot be detached because %s; %s", output.BranchName(e.displayName()), output.Dim(e.StatusMessage), repairHint(&e))
	case LifecycleCurrent:
		return "cannot detach from inside the worktree; cd to main repo first"
	}
	if e.Lifecycle.Exists() && e.Lifecycle.IsDirty() && !policy.DiscardsChanges() {
		return "worktree has uncommitted changes; use --force to override"
	}
	return ""
}

func inspectWorktreeEntry(ctx context.Context, eng engine.Engine, wt engine.WorktreeInfo, graph *engine.StackGraph, currentAnchor string, branchesByPath map[WorktreePath]string) Entry {
	entry := Entry{
		Name:         wt.Name,
		AnchorBranch: wt.AnchorBranch,
		Path:         wt.Path,
		Lifecycle: WorktreeLifecycle{
			Registration: RegistrationStateInvalid,
			Presence:     WorktreePresent,
			Checkout:     WorktreeCheckoutElsewhere,
			Changes:      WorktreeChangesClean,
			Remove:       LifecycleNeedsRepair,
			Detach:       LifecycleNeedsRepair,
		},
		StatusMessage: "registration is invalid",
		registration:  wt,
	}
	if currentAnchor != "" && wt.AnchorBranch == currentAnchor {
		entry.Lifecycle.Checkout = WorktreeCheckoutCurrent
	}

	if _, statErr := os.Stat(wt.Path.String()); errors.Is(statErr, os.ErrNotExist) {
		entry.Lifecycle.Presence = WorktreeMissing
	}

	if entry.Lifecycle.Exists() {
		entry.Session = session.Read(wt.Path)
		canonicalPath, err := git.CanonicalWorktreePath(wt.Path)
		if err == nil {
			entry.CurrentBranch = branchesByPath[canonicalPath]
		}

		isDirty, err := eng.WorktreeHasUncommittedChanges(ctx, wt.Path)
		if err == nil {
			if isDirty && (entry.Session == nil || entry.Session.State != session.Archived) {
				entry.Lifecycle.Changes = WorktreeChangesDirty
			}
		}
	}

	anchorBranch := eng.GetBranch(wt.AnchorBranch)
	anchorExists := eng.BranchNames().Contains(wt.AnchorBranch)

	switch {
	case anchorExists && eng.IsWorktreeAnchor(anchorBranch):
		entry.Lifecycle.Registration = RegistrationStateOK
		entry.StatusMessage = "healthy"
		children := graph.Children(anchorBranch)
		entry.RootBranches = append(entry.RootBranches, children...)

		descendants := graph.Upstack(anchorBranch, engine.ExcludeCurrentBranch)
		entry.StackSize = len(descendants)
		entry.Lifecycle.Detach = LifecycleAllowed
		if len(children) == 0 {
			entry.Lifecycle.Remove = LifecycleAllowed
		} else {
			entry.Lifecycle.Remove = LifecycleHasBranches
		}
		if entry.Lifecycle.IsCurrent() {
			entry.Lifecycle.Remove = LifecycleCurrent
			entry.Lifecycle.Detach = LifecycleCurrent
		}

		switch {
		case !entry.Lifecycle.Exists():
			entry.StatusMessage = "worktree directory is missing"
		case entry.Lifecycle.IsDirty():
			entry.StatusMessage = "has uncommitted changes"
		case len(children) == 0:
			entry.StatusMessage = "empty anchor"
		}

	case anchorExists:
		entry.Lifecycle.Registration = RegistrationStateLegacy
		entry.StatusMessage = "legacy registration points at a real branch"
		entry.RootBranches = []string{wt.AnchorBranch}

		descendants := graph.Upstack(anchorBranch, engine.IncludeCurrentBranch)
		entry.StackSize = len(descendants)

		if !entry.Lifecycle.Exists() {
			entry.StatusMessage = "legacy registration points at a real branch and the directory is missing"
		}

	default:
		entry.StatusMessage = "registered anchor branch is missing"
		if !entry.Lifecycle.IsCurrent() {
			entry.Lifecycle.Detach = LifecycleAllowed
		}

		if entry.CurrentBranch != "" {
			currentBranch := eng.GetBranch(entry.CurrentBranch)
			if currentBranch.IsTracked() {
				stackRoot := eng.GetStackRootForBranch(currentBranch)
				if stackRoot != "" {
					entry.RootBranches = []string{stackRoot}
				} else {
					entry.RootBranches = []string{entry.CurrentBranch}
				}
			}
		}

		switch {
		case !entry.Lifecycle.Exists():
			entry.StatusMessage = "registration is stale and the directory is missing"
			if !entry.Lifecycle.IsCurrent() {
				entry.Lifecycle.Remove = LifecycleAllowed
			}
		case entry.CurrentBranch == "":
			entry.StatusMessage = "registration is invalid and worktree is detached"
			if !entry.Lifecycle.IsCurrent() {
				entry.Lifecycle.Remove = LifecycleAllowed
			}
		case len(entry.RootBranches) == 0:
			entry.StatusMessage = "registration is invalid and worktree branch is untracked"
			if !entry.Lifecycle.IsCurrent() {
				entry.Lifecycle.Remove = LifecycleAllowed
			}
		}
	}

	if entry.Session.RemovalBlocker() != "" {
		entry.Lifecycle.Remove = LifecycleSession
		entry.Lifecycle.Detach = LifecycleSession
	}
	return entry
}

func listEntries(ctx context.Context, deps Deps, opts ListOptions) (*ListResult, error) {
	worktrees, err := deps.Engine.ListManagedWorktrees(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list managed worktrees: %w", err)
	}

	result := &ListResult{
		Worktrees: make([]Entry, 0, len(worktrees)),
	}

	if deps.Here.InManagedWorktree && deps.Here.Worktree != nil {
		result.CurrentAnchor = deps.Here.Worktree.AnchorBranch
	}

	graph := deps.Engine.Graph(ctx, engine.SortStrategyAlphabetical)
	gitWorktrees, gitErr := deps.Engine.ListWorktrees(ctx)
	branchesByPath := make(map[WorktreePath]string, len(gitWorktrees))
	if gitErr == nil {
		for _, worktree := range gitWorktrees {
			canonicalPath, err := git.CanonicalWorktreePath(worktree.Path)
			if err == nil {
				branchesByPath[canonicalPath] = worktree.Branch
			}
		}
	}

	owners := make(map[string]string, len(worktrees))
	for _, wt := range worktrees {
		owners[wt.AnchorBranch] = wt.DisplayName()
	}
	for _, wt := range worktrees {
		if opts.Scope != "" && deps.Engine.GetBranch(wt.AnchorBranch).Scope().String() != opts.Scope {
			continue
		}
		entry := inspectWorktreeEntry(ctx, deps.Engine, wt, graph, result.CurrentAnchor, branchesByPath)
		if opts.Selector != "" && entry.AnchorBranch != opts.Selector.String() && entry.Name != engine.WorktreeName(opts.Selector) {
			continue
		}
		entry.Dependency = inspectDependency(ctx, deps.Engine, graph.Snapshot(), wt.AnchorBranch, owners)
		if opts.Archived && (entry.Session == nil || entry.Session.State != session.Archived) {
			continue
		}
		if opts.Abandoned && !entry.Abandoned() {
			continue
		}
		if opts.NeedsAttention && !entry.needsAttention() {
			continue
		}
		result.Worktrees = append(result.Worktrees, entry)
	}

	if gitErr != nil {
		result.OwnershipWarnings = []string{fmt.Sprintf("could not inspect Git worktrees for ownership conflicts: %v", gitErr)}
	} else {
		result.OwnershipWarnings = ownershipWarnings(ctx, deps.Engine, gitWorktrees)
	}

	return result, nil
}

// OwnershipWarningsEngine is the engine surface ownership warnings read.
type OwnershipWarningsEngine interface {
	ListWorktrees(ctx context.Context) (git.WorktreeList, error)
	OwningWorktree(ctx context.Context, branch engine.Branch) (*engine.WorktreeInfo, error)
	GetBranch(name string) engine.Branch
}

// OwnershipWarnings reports branches whose physical checkout location does not
// match the worktree that owns their stack. Exported so commands that mutate
// across the whole repository — sync in particular — can surface divergence at
// the time it matters, not only when someone happens to run `worktree list`.
func OwnershipWarnings(ctx context.Context, eng OwnershipWarningsEngine) []string {
	gitWorktrees, err := eng.ListWorktrees(ctx)
	if err != nil {
		return []string{fmt.Sprintf("could not inspect Git worktrees for ownership conflicts: %v", err)}
	}
	return ownershipWarnings(ctx, eng, gitWorktrees)
}

func ownershipWarnings(ctx context.Context, eng OwnershipWarningsEngine, gitWorktrees git.WorktreeList) []string {
	// Ask git which checkout is the main one rather than trusting the engine's
	// repo root: an engine constructed inside a managed worktree reports that
	// worktree as its root, so the real main repository never matches and every
	// branch checked out there gets reported as an unmanaged worktree. A warning
	// channel that cries wolf on every sync is one nobody reads.
	mainRepoPath, err := git.CanonicalWorktreePath(gitWorktrees.MainPath())
	if err != nil {
		return []string{fmt.Sprintf("could not canonicalize the main repository path: %v", err)}
	}

	warnings := make([]string, 0)
	for _, gitWorktree := range gitWorktrees {
		if gitWorktree.Branch == "" {
			// Porcelain does not identify the branch for detached worktrees, so
			// it cannot establish stack ownership without a more expensive
			// commit-membership scan.
			continue
		}

		actualPath, pathErr := git.CanonicalWorktreePath(gitWorktree.Path)
		if pathErr != nil {
			warnings = append(warnings, fmt.Sprintf("could not canonicalize Git worktree path %s: %v", gitWorktree.Path, pathErr))
			continue
		}

		owner, ownerErr := eng.OwningWorktree(ctx, eng.GetBranch(gitWorktree.Branch))
		if ownerErr != nil {
			warnings = append(warnings, fmt.Sprintf("could not determine owner for branch %s checked out at %s: %v", gitWorktree.Branch, gitWorktree.Path, ownerErr))
			continue
		}
		if owner == nil {
			if actualPath != mainRepoPath {
				warnings = append(warnings, fmt.Sprintf("branch %s is checked out in unmanaged worktree %s", gitWorktree.Branch, gitWorktree.Path))
			}
			continue
		}

		expectedPath, expectedPathErr := git.CanonicalWorktreePath(owner.Path)
		if expectedPathErr != nil {
			warnings = append(warnings, fmt.Sprintf("could not canonicalize registered path %s for branch %s: %v", owner.Path, gitWorktree.Branch, expectedPathErr))
			continue
		}
		if actualPath != expectedPath {
			warnings = append(warnings, fmt.Sprintf("branch %s belongs to managed worktree %s (%s) but is checked out at %s", gitWorktree.Branch, owner.DisplayName(), owner.Path, gitWorktree.Path))
		}
	}

	return slices.Compact(slices.Sorted(slices.Values(warnings)))
}

// ListAction lists all managed worktrees
func ListAction(ctx context.Context, deps Deps, opts ListOptions) (*ListResult, error) {
	return listEntries(ctx, deps, opts)
}

// findWorktreeByNameOrBranch looks up a worktree by name or anchor branch
func findWorktreeByNameOrBranch(ctx context.Context, deps Deps, selector WorktreeSelector) (*engine.WorktreeInfo, error) {
	nameOrBranch := selector.String()
	// First try by anchor branch (original behavior)
	wtInfo, err := deps.Engine.GetWorktreeForStack(ctx, nameOrBranch)
	if err != nil {
		return nil, fmt.Errorf("failed to get worktree info: %w", err)
	}
	if wtInfo != nil {
		return wtInfo, nil
	}

	// If not found, try to find by worktree name
	worktrees, err := deps.Engine.ListManagedWorktrees(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees: %w", err)
	}
	for _, wt := range worktrees {
		if wt.Name == engine.WorktreeName(nameOrBranch) {
			return &wt, nil
		}
	}

	return nil, fmt.Errorf("no worktree found for %s", output.BranchName(nameOrBranch))
}

func getWorktreeEntry(ctx context.Context, deps Deps, selector WorktreeSelector) (*Entry, error) {
	result, err := listEntries(ctx, deps, ListOptions{Selector: selector})
	if err != nil {
		return nil, err
	}
	if len(result.Worktrees) == 0 {
		return nil, fmt.Errorf("no worktree found for %s", output.BranchName(selector.String()))
	}
	entry := result.Worktrees[0]
	return &entry, nil
}

func repairHint(entry *Entry) string {
	return fmt.Sprintf("run 'stackit worktree repair %s' first", entry.displayName())
}
