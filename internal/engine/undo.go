// Package engine provides undo/redo functionality through state snapshots
package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/getstackit/stackit/internal/git"
)

const (
	// DefaultMaxUndoStackDepth is the default number of snapshots we keep
	DefaultMaxUndoStackDepth = 10
	// UndoDir is the path, relative to the git directory, where undo snapshots
	// are stored. It is joined onto git.GetGitDir rather than onto the repo
	// root: in a linked worktree `.git` is a file, so joining onto the root
	// gives a path under a file and every snapshot write fails with ENOTDIR.
	// Resolving the git directory also gives each worktree its own undo stack,
	// which is what you want — a snapshot's working-tree capture belongs to the
	// tree it was taken from.
	UndoDir = "stackit/undo"
	// UndoRefPrefix anchors the working-tree captures taken with each snapshot.
	// `git stash create` produces an unreachable commit, which `git gc` is free
	// to collect; a ref keeps the user's uncommitted work alive until the
	// snapshot it belongs to is pruned.
	UndoRefPrefix = "refs/stackit/undo/"
	// jsonExt is the file extension for snapshot files
	jsonExt = ".json"
)

// Snapshot represents a saved state of the repository
type Snapshot struct {
	Timestamp     time.Time      `json:"timestamp"`
	Command       string         `json:"command"`
	Args          []string       `json:"args"`
	CurrentBranch string         `json:"current_branch"`
	BranchSHAs    RevisionMap    `json:"branch_shas"`   // branch name -> SHA
	MetadataSHAs  MetadataSHAMap `json:"metadata_shas"` // branch name -> metadata ref SHA
	// WorktreeSHA is a stash commit holding the uncommitted changes the
	// command was about to consume. Empty when the working tree was clean, or
	// when it could not be captured.
	WorktreeSHA string `json:"worktree_sha,omitempty"`
	// IntentToAddPaths restores index flags that a stash commit cannot encode.
	IntentToAddPaths []string `json:"intent_to_add_paths,omitempty"`
	// UntrackedSHA is a commit holding the untracked files present alongside
	// it. Stashes exclude untracked files, but a command that stages
	// everything commits them, so a rollback deletes their only copy.
	UntrackedSHA string `json:"untracked_sha,omitempty"`
}

// SnapshotInfo provides metadata about a snapshot for display
type SnapshotInfo struct {
	ID          string    // Filename without extension
	Command     string    // Command name
	Args        []string  // Command arguments
	Timestamp   time.Time // When the snapshot was taken
	HeadSHA     string    // SHA of the current branch at snapshot time
	DisplayName string    // Human-readable description
}

// WorktreeCapture selects how much uncommitted work a snapshot records.
//
// Each level costs more than the one below it, so a command asks for exactly
// what it can consume and no more.
type WorktreeCapture int

const (
	// WorktreeCaptureNone records refs only. Reconcilers (restack, sync) hold
	// back a worktree with uncommitted changes rather than rebasing it, so they
	// have nothing to consume and nothing to capture; paying `git stash create`
	// on every one of them would be ~35ms of pure overhead per invocation on a
	// 30k-file repository.
	WorktreeCaptureNone WorktreeCapture = iota
	// WorktreeCaptureTracked records a stash of the index and tracked
	// modifications. That includes new files the user staged themselves: they
	// are in the index, so the stash's index tree holds them. Use it for
	// commands that commit what is staged, or that stage with `git add -u` or
	// `git add -p` — neither ever picks up an untracked file.
	WorktreeCaptureTracked
	// WorktreeCaptureUntracked additionally records every untracked,
	// non-ignored file. A stash cannot hold those, and a command that runs
	// `git add -A` commits them, so a rollback would delete their only copy.
	//
	// This hashes the full content of every untracked file on every snapshot,
	// so reserve it for invocations that will actually stage untracked files:
	// `create --all`, `modify --all`, and split.
	WorktreeCaptureUntracked
)

// SnapshotOptions contains options for taking a snapshot
type SnapshotOptions struct {
	Command string
	Args    []string
	// Capture records uncommitted changes alongside the branch SHAs. Commands
	// that turn the working tree into a commit (modify, create, absorb, split)
	// must set it — restoring their snapshot without the working tree destroys
	// work the user never committed themselves.
	Capture WorktreeCapture
}

// getUndoDir returns the path to the undo directory
func getUndoDir(repoRoot string) string {
	return filepath.Join(git.GetGitDir(repoRoot), UndoDir)
}

// ensureUndoDir creates the undo directory if it doesn't exist
func ensureUndoDir(repoRoot string) error {
	dir := getUndoDir(repoRoot)
	return os.MkdirAll(dir, 0750)
}

// getSnapshotFilename generates a filename for a snapshot
func getSnapshotFilename(timestamp time.Time, command string) string {
	// Format: YYYYMMDDHHMMSS_command.json
	// This ensures chronological ordering when sorted by filename
	return fmt.Sprintf("%s_%s.json", timestamp.Format("20060102150405.000"), command)
}

// snapshotWorktreeRef names the ref anchoring a snapshot's working-tree capture.
func snapshotWorktreeRef(snapshotID string) string {
	return UndoRefPrefix + snapshotID
}

// snapshotUntrackedRef names the ref anchoring a snapshot's untracked-file
// capture. It is a sibling of snapshotWorktreeRef rather than a child, which
// Git would reject as a directory/file conflict.
func snapshotUntrackedRef(snapshotID string) string {
	return UndoRefPrefix + snapshotID + "-untracked"
}

// parseSnapshotFilename extracts timestamp and command from a filename
func parseSnapshotFilename(filename string) (time.Time, string, error) {
	// Remove .json extension
	base, ok := strings.CutSuffix(filename, jsonExt)
	if !ok || base == "" {
		return time.Time{}, "", fmt.Errorf("invalid snapshot filename: %s", filename)
	}

	// Split on last underscore
	lastUnderscore := -1
	for i := len(base) - 1; i >= 0; i-- {
		if base[i] == '_' {
			lastUnderscore = i
			break
		}
	}
	if lastUnderscore == -1 {
		return time.Time{}, "", fmt.Errorf("invalid snapshot filename format: %s", filename)
	}

	timestampStr := base[:lastUnderscore]
	command := base[lastUnderscore+1:]

	timestamp, err := time.ParseInLocation("20060102150405.000", timestampStr, time.Local)
	if err != nil {
		// Try without milliseconds for backward compatibility
		var err2 error
		timestamp, err2 = time.ParseInLocation("20060102150405", timestampStr, time.Local)
		if err2 != nil {
			return time.Time{}, "", fmt.Errorf("failed to parse timestamp: %w", err)
		}
	}

	return timestamp, command, nil
}

// TakeSnapshot captures the current state of the repository, including the
// uncommitted changes the command is about to consume.
func (e *engineImpl) TakeSnapshot(ctx context.Context, opts SnapshotOptions) error {
	timestamp := time.Now()
	filename := getSnapshotFilename(timestamp, opts.Command)
	snapshotID := strings.TrimSuffix(filename, jsonExt)

	// Capture before taking the lock: it only talks to git, and hashing a
	// large working tree must not stall readers of a long-lived engine (the
	// API server keeps one per repository). Both captures are best effort and
	// cannot fail the snapshot.
	var capture git.StashCapture
	var untrackedSHA string
	if opts.Capture >= WorktreeCaptureTracked {
		capture = e.captureWorktree(ctx, snapshotID, opts.Command)
	}
	if opts.Capture >= WorktreeCaptureUntracked {
		untrackedSHA = e.captureUntracked(ctx, snapshotID, opts.Command)
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastSnapshotID = ""

	// Ensure undo directory exists
	if err := ensureUndoDir(e.repoRoot); err != nil {
		return fmt.Errorf("failed to create undo directory: %w", err)
	}

	// Get current branch
	currentBranch := e.currentBranch

	// Get all branch SHAs in one git rev-parse call; misses (deleted branches) are omitted.
	branchSHAs, _ := e.git.ReadRevisions(ctx, e.state.branches...).ValuesAndErrors()
	if branchSHAs == nil {
		branchSHAs = make(map[string]string)
	}

	// Get all metadata ref SHAs
	metadataRefs, err := e.metadata.ListMetadata(ctx)
	if err != nil {
		// If we can't get metadata refs, continue with empty map
		metadataRefs = make(map[string]string)
	}

	// Convert metadata refs to branch name -> SHA mapping
	metadataSHAs := make(MetadataSHAMap)
	maps.Copy(metadataSHAs, metadataRefs)

	snapshot := &Snapshot{
		Timestamp:        timestamp,
		Command:          opts.Command,
		Args:             opts.Args,
		CurrentBranch:    currentBranch,
		BranchSHAs:       branchSHAs,
		MetadataSHAs:     metadataSHAs,
		WorktreeSHA:      capture.SHA,
		IntentToAddPaths: capture.IntentToAddPaths,
		UntrackedSHA:     untrackedSHA,
	}

	// Serialize to JSON
	jsonData, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal snapshot: %w", err)
	}

	// Write to file
	filePath := filepath.Join(getUndoDir(e.repoRoot), filename)
	if err := os.WriteFile(filePath, jsonData, 0600); err != nil {
		return fmt.Errorf("failed to write snapshot: %w", err)
	}

	// Remember what this run recorded. A conflict workflow binds its rollback
	// to this exact snapshot, so that an abort can never restore an unrelated
	// command's snapshot — see EnterConflictWorkflow.
	e.lastSnapshotID = snapshotID

	// Enforce max stack depth by removing oldest snapshots. Best-effort: the
	// snapshot above was already saved, so a failure here just means the
	// undo stack temporarily exceeds the configured max depth.
	_ = e.enforceMaxStackDepth(ctx) //nolint:errcheck // best-effort

	return nil
}

// captureWorktree records the uncommitted changes present when the snapshot is
// taken, so restoring the snapshot can hand them back.
//
// Rolling branch refs back is only half of "put me back where I started":
// commands like modify and create turn the working tree into a commit, and a
// ref-only rollback leaves that work reachable through nothing but the reflog.
//
// Best effort throughout — a repository that cannot be stashed (mid-rebase, for
// instance) still gets a ref-only snapshot, which is what every snapshot was
// before this existed.
func (e *engineImpl) captureWorktree(ctx context.Context, snapshotID, command string) git.StashCapture {
	capture, err := e.git.StashCreate(ctx, fmt.Sprintf("stackit snapshot: %s", command))
	if err != nil || capture.SHA == "" {
		return git.StashCapture{}
	}
	// The commit is unreachable until it is anchored. An un-anchored capture is
	// still worth recording — gc is unlikely to run in the seconds before an
	// abort — so a failed anchor does not discard it.
	_ = e.git.UpdateRefs(ctx, []git.RefUpdate{{RefName: snapshotWorktreeRef(snapshotID), NewSHA: capture.SHA}}, "")
	return capture
}

// captureUntracked records the untracked files a stash cannot hold. Best effort,
// for the same reasons as captureWorktree.
func (e *engineImpl) captureUntracked(ctx context.Context, snapshotID, command string) string {
	sha, err := e.git.CaptureUntracked(ctx, fmt.Sprintf("stackit snapshot (untracked): %s", command))
	if err != nil || sha == "" {
		return ""
	}
	_ = e.git.UpdateRefs(ctx, []git.RefUpdate{{RefName: snapshotUntrackedRef(snapshotID), NewSHA: sha}}, "")
	return sha
}

// RestoreWorktree re-applies the uncommitted changes captured with a snapshot,
// reporting whether there was anything to restore. A failure names the ref the
// capture is anchored under, so the work stays recoverable by hand.
//
// Callers restore the snapshot's refs first: the capture was taken against
// those commits, so applying it to the rolled-back tree is a clean apply.
func (e *engineImpl) RestoreWorktree(ctx context.Context, snapshotID string) (bool, error) {
	snapshot, err := e.LoadSnapshot(snapshotID)
	if err != nil {
		return false, fmt.Errorf("failed to load snapshot: %w", err)
	}
	if snapshot.WorktreeSHA == "" && snapshot.UntrackedSHA == "" {
		return false, nil
	}

	// Tracked content first, while the rolled-back tree still matches the
	// commits the stash was created against. Untracked files are additive and
	// never collide with it.
	if snapshot.WorktreeSHA != "" {
		if err := e.restoreStash(ctx, snapshot.WorktreeSHA); err != nil {
			return false, fmt.Errorf("%w (recover them with: git stash apply %s)", err, snapshotWorktreeRef(snapshotID))
		}
		if err := e.git.RestoreIntentToAdd(ctx, snapshot.IntentToAddPaths); err != nil {
			return false, err
		}
	}

	restored := snapshot.WorktreeSHA != ""
	if snapshot.UntrackedSHA != "" {
		// The count matters: every captured file may already be on disk, in
		// which case the restore is a deliberate no-op and saying "restored
		// your uncommitted changes" would be a lie.
		count, err := e.git.RestoreUntracked(ctx, snapshot.UntrackedSHA)
		if err != nil {
			return false, fmt.Errorf("%w (recover them by extracting 'git archive %s' into a new, empty directory)", err, snapshotUntrackedRef(snapshotID))
		}
		restored = restored || count > 0
	}

	return restored, nil
}

// restoreStash re-applies a captured stash, preferring the staged/unstaged
// split it was created with.
func (e *engineImpl) restoreStash(ctx context.Context, stashSHA string) error {
	indexErr := e.git.StashApplyRef(ctx, stashSHA, git.StashApplyWithIndex)
	if indexErr == nil {
		return nil
	}

	// --index writes the working tree first and reinstates the staged/unstaged
	// split afterwards, so a failure can leave the changes already applied and
	// only the split missing. Retrying then applies the same diff onto itself
	// and litters the tree with conflict markers. Callers arrive here with a
	// clean tree — refs restored, working tree reset — so a tree that is still
	// clean is proof the failed attempt wrote nothing and a retry is safe.
	dirty, dirtyErr := e.git.WorktreeHasTrackedChanges(ctx, e.worktreeRoot())
	if dirtyErr != nil || dirty {
		return fmt.Errorf("failed to restore uncommitted changes: %w", indexErr)
	}

	// Nothing landed. Losing which hunks were staged beats losing the changes.
	if err := e.git.StashApplyRef(ctx, stashSHA, git.StashApplyWorktreeOnly); err != nil {
		return fmt.Errorf("failed to restore uncommitted changes: %w", err)
	}
	return nil
}

// LastSnapshotID returns the snapshot this engine recorded, or empty when it
// has taken none. It answers "did the command now running record a rollback
// point", which is what binds a conflict workflow to its own snapshot.
//
// That reading holds because the CLI runs one command per process, so an
// engine that has taken no snapshot reports empty. A long-lived engine — the
// API server keeps one per repository across requests — carries the value
// forward until the next snapshot attempt. TakeSnapshot clears it before any
// fallible work; commands that skip snapshots must call ClearLastSnapshotID.
// Every command that can enter the conflict workflow must attempt a snapshot
// or explicitly clear this binding before its first mutation.
func (e *engineImpl) LastSnapshotID() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.lastSnapshotID
}

// ClearLastSnapshotID prevents a command that skips snapshots from inheriting
// a previous command's rollback point on a reused engine.
func (e *engineImpl) ClearLastSnapshotID() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastSnapshotID = ""
}

// enforceMaxStackDepth removes the oldest snapshots if we exceed MaxUndoStackDepth
func (e *engineImpl) enforceMaxStackDepth(ctx context.Context) error {
	dir := getUndoDir(e.repoRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read undo directory: %w", err)
	}

	// Filter to only .json files
	var snapshots []os.DirEntry
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
			snapshots = append(snapshots, entry)
		}
	}

	// If we're under the limit, nothing to do
	if len(snapshots) <= e.maxUndoStackDepth {
		return nil
	}

	// Sort by filename (which includes timestamp, so chronological)
	slices.SortFunc(snapshots, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})

	// Delete oldest snapshots
	toDelete := len(snapshots) - e.maxUndoStackDepth
	var captureRefs []string
	for i := range toDelete {
		// Read the snapshot before removing it: it names the captures that
		// have to go with it. Snapshots that captured nothing — every command
		// that does not consume the working tree — contribute no refs, so
		// pruning them stays free of git processes.
		snapshotID := strings.TrimSuffix(snapshots[i].Name(), jsonExt)
		var owned []string
		if snapshot, err := e.LoadSnapshot(snapshotID); err == nil {
			if snapshot.WorktreeSHA != "" {
				owned = append(owned, snapshotWorktreeRef(snapshotID))
			}
			if snapshot.UntrackedSHA != "" {
				owned = append(owned, snapshotUntrackedRef(snapshotID))
			}
		}

		filePath := filepath.Join(dir, snapshots[i].Name())
		if err := os.Remove(filePath); err != nil {
			// Continue deleting others even if one fails. The captures stay
			// anchored: a snapshot still on disk names them, and dropping its
			// refs would leave it pointing at commits gc is free to collect.
			continue
		}
		captureRefs = append(captureRefs, owned...)
	}

	// The captures are only reachable through these refs, so they go when the
	// snapshots that own them go. One batched write, not one per ref.
	if len(captureRefs) > 0 {
		_ = e.git.DeleteRefs(ctx, captureRefs...)
	}

	return nil
}

// Snapshots returns a list of all available snapshots, sorted by time (newest first)
func (e *engineImpl) Snapshots() ([]SnapshotInfo, error) {
	dir := getUndoDir(e.repoRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SnapshotInfo{}, nil
		}
		return nil, fmt.Errorf("failed to read undo directory: %w", err)
	}

	snapshots := make([]SnapshotInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != jsonExt {
			continue
		}

		// Parse filename to get timestamp and command
		timestamp, command, err := parseSnapshotFilename(entry.Name())
		if err != nil {
			// Skip invalid filenames
			continue
		}

		// Read the snapshot to get args
		filePath := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}

		var snapshot Snapshot
		if err := json.Unmarshal(data, &snapshot); err != nil {
			continue
		}

		// Get HEAD SHA from snapshot (current branch's SHA at snapshot time)
		headSHA := snapshot.BranchSHAs[snapshot.CurrentBranch]

		// Generate display name
		displayName := formatSnapshotDisplay(command, snapshot.Args, timestamp, headSHA)

		snapshots = append(snapshots, SnapshotInfo{
			ID:          strings.TrimSuffix(entry.Name(), jsonExt),
			Command:     command,
			Args:        snapshot.Args,
			Timestamp:   timestamp,
			HeadSHA:     headSHA,
			DisplayName: displayName,
		})
	}

	// Sort by timestamp (newest first)
	slices.SortFunc(snapshots, func(a, b SnapshotInfo) int {
		// Newest first; ties break on ID (filename), also descending.
		return cmp.Or(b.Timestamp.Compare(a.Timestamp), strings.Compare(b.ID, a.ID))
	})

	return snapshots, nil
}

// formatSnapshotDisplay creates a human-readable description of a snapshot
func formatSnapshotDisplay(command string, args []string, timestamp time.Time, headSHA string) string {
	// Truncate SHA to 12 chars
	shortSHA := headSHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}

	// Format timestamp in local time
	timeStr := timestamp.Local().Format("2006-01-02 15:04:05")

	// Format command tag in uppercase brackets
	tag := strings.ToUpper(command)

	// Build description from args
	description := command
	if len(args) > 0 {
		displayArgs := args
		if len(displayArgs) > 2 {
			displayArgs = displayArgs[:2]
		}
		description = fmt.Sprintf("%s %s", command, strings.Join(displayArgs, " "))
	}

	return fmt.Sprintf("%s %s [%s] %s", shortSHA, timeStr, tag, description)
}

// LoadSnapshot loads a snapshot by ID (filename without .json)
func (e *engineImpl) LoadSnapshot(snapshotID string) (*Snapshot, error) {
	dir := getUndoDir(e.repoRoot)
	filePath := filepath.Join(dir, snapshotID+jsonExt)

	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read snapshot: %w", err)
	}

	var snapshot Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("failed to parse snapshot: %w", err)
	}

	return &snapshot, nil
}

// RestoreSnapshot restores the repository to the state captured in a snapshot
func (e *engineImpl) RestoreSnapshot(ctx context.Context, snapshotID string) error {
	// Load the snapshot
	snapshot, err := e.LoadSnapshot(snapshotID)
	if err != nil {
		return fmt.Errorf("failed to load snapshot: %w", err)
	}

	return e.restoreSnapshot(ctx, snapshot, nil, nil)
}

// ReattachAfterAbort returns a detached checkout to its original branch
// without rolling back refs or discarding edits restored by autostash.
func (e *engineImpl) ReattachAfterAbort(ctx context.Context, branch string) error {
	if branch == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	current, err := e.git.GetWorktreeCurrentBranch(ctx, e.worktreeRoot())
	if err != nil || current != "" {
		return err
	}
	// The original branch may no longer exist. Never guess a remote
	// tracking branch or interpret the name as a path to restore.
	if _, err := e.git.Run(ctx, "switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules", "--", branch); err != nil {
		return fmt.Errorf("could not return to %s without overwriting work: %w", branch, err)
	}
	e.currentBranch = branch
	return nil
}

// AbortBranchTips records live branch refs and absences that a snapshot
// restore may need to reverse, before handing a conflict to the user.
func (e *engineImpl) AbortBranchTips(ctx context.Context, snapshotID string) (map[string]string, error) {
	snapshot, err := e.LoadSnapshot(snapshotID)
	if err != nil {
		return nil, err
	}
	tips, err := e.git.ListRefs(ctx, git.BranchRefPrefix)
	if err != nil {
		return nil, err
	}
	for name := range snapshot.BranchSHAs {
		ref := git.BranchRefName(name)
		if _, exists := tips[ref]; !exists {
			tips[ref] = ""
		}
	}
	return tips, nil
}

// PrepareAbort verifies the bound snapshot before unwinding Git. Replan
// under the lock when applying, since Git and other worktrees can change.
func (e *engineImpl) PrepareAbort(ctx context.Context, snapshot *Snapshot, moves git.RestackMoves, branchTips map[string]string) (func(context.Context) error, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	plan, err := e.planRestore(ctx, snapshot, moves, branchTips)
	if err != nil {
		return nil, err
	}
	if err := plan.checkAbortBranchTips(branchTips); err != nil {
		return nil, err
	}
	if err := e.git.CheckRefUpdates(ctx, plan.updates); err != nil {
		return nil, fmt.Errorf("cannot prepare snapshot ref transaction: %w", err)
	}
	return func(ctx context.Context) error {
		return e.restoreSnapshot(ctx, snapshot, moves, branchTips)
	}, nil
}

func (e *engineImpl) planRestore(ctx context.Context, snapshot *Snapshot, moves git.RestackMoves, branchTips map[string]string) (*snapshotPlan, error) {
	// A hard reset can overwrite untracked files that obstruct the restored
	// tree. Inspect the snapshot's commit before changing any refs, while the
	// index still correctly identifies the user's untracked work.
	if target := snapshot.BranchSHAs[snapshot.CurrentBranch]; target != "" {
		untracked, err := e.git.GetUntrackedFilesIn(ctx, e.worktreeRoot())
		if err != nil {
			return nil, fmt.Errorf("failed to inspect untracked files before restoring snapshot: %w", err)
		}
		// A hard reset ignores .gitignore. Keep unrelated ignored files in
		// place, but refuse an incoming file or directory that obstructs one.
		ignored, err := e.git.ListIgnoredFiles(ctx, e.worktreeRoot())
		if err != nil {
			return nil, fmt.Errorf("failed to inspect ignored files before restoring snapshot: %w", err)
		}
		switch collides, known := e.git.TreeContainsAnyPath(ctx, target, append(untracked, ignored...)); {
		case !known:
			return nil, errors.New("could not compare untracked files against the snapshot; repository state was not restored")
		case collides:
			return nil, errors.New("restoring the snapshot would overwrite untracked files; move conflicting files (including ignored files) aside first")
		}
	}

	return e.snapshotUpdates(ctx, snapshot, moves, branchTips)
}

func (e *engineImpl) restoreSnapshot(ctx context.Context, snapshot *Snapshot, moves git.RestackMoves, branchTips map[string]string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	plan, err := e.planRestore(ctx, snapshot, moves, branchTips)
	if err != nil {
		return fmt.Errorf("cannot prepare snapshot restore: %w", err)
	}
	if branchTips != nil {
		if err := plan.checkAbortBranchTips(branchTips); err != nil {
			return err
		}
	}
	original := e.currentBranch
	from, rename := plan.prefixRename(snapshot)
	updates := plan.updates
	// Leave the current branch before deleting it or rewriting it on the
	// way back to a different branch. After continue, rewriting the resolved
	// child's ref first would make its index look like staged changes and
	// Git could refuse the subsequent checkout of the parent.
	for _, update := range updates {
		if update.RefName != git.BranchRefName(original) || update.VerifyOnly {
			continue
		}
		target := snapshot.CurrentBranch
		if !update.IsDelete && target == original {
			break
		}
		if target == "" || !slices.Contains(e.state.branches, target) {
			if !update.IsDelete {
				break
			}
			target = e.trunk
		}
		if err := e.git.CheckoutBranchPreservingIgnored(ctx, target); err != nil {
			return fmt.Errorf("failed to switch branches before restore: %w", err)
		}
		e.currentBranch = target
		break
	}

	// If publication fails, undo the preparatory rename or checkout too.
	switched := original != "" && original != e.currentBranch
	restoreCheckout := func(failure error) error {
		if switched {
			if err := e.git.CheckoutBranchPreservingIgnored(context.WithoutCancel(ctx), original); err != nil {
				return errors.Join(failure, fmt.Errorf("cannot return to %s: %w", original, err))
			}
		}
		e.currentBranch = original
		return failure
	}
	if rename {
		if err := e.git.RenameBranch(ctx, from, snapshot.CurrentBranch); err != nil {
			return restoreCheckout(fmt.Errorf("cannot reverse rename: %w", err))
		}
	}

	reflogMessage := fmt.Sprintf("stackit undo: restored to before '%s'", snapshot.Command)
	updateRefs := e.git.UpdateRefs
	if branchTips == nil {
		updateRefs = e.updateSnapshotRefs
	}
	if err := updateRefs(ctx, updates, reflogMessage); err != nil {
		failure := fmt.Errorf("failed to restore snapshot atomically: %w", err)
		if rename {
			if err := e.git.RenameBranch(context.WithoutCancel(ctx), snapshot.CurrentBranch, from); err != nil {
				return errors.Join(failure, fmt.Errorf("cannot roll back rename: %w", err))
			}
		}
		return restoreCheckout(failure)
	}

	// Finish all checkouts after publication, even if one refresh fails.
	// read-tree carries unrelated saves forward and refuses conflicting edits.
	ctx = context.WithoutCancel(ctx)
	var refreshErr error
	for name, move := range plan.refresh {
		reverse := git.BranchRefUpdate{Branch: name, ExpectedOld: move.After, NewRevision: move.Before}
		refreshErr = errors.Join(refreshErr, git.RefreshRestackCheckout(ctx, e.git, move.Path, reverse))
	}

	// Rebuild engine state
	if err := e.rebuildInternal(ctx, refreshCurrentBranchFromGit); err != nil {
		return fmt.Errorf("failed to rebuild engine after restore: %w", err)
	}

	// Restore HEAD to the original branch
	if snapshot.CurrentBranch != "" {
		// Check if the branch still exists
		branchExists := slices.Contains(e.state.branches, snapshot.CurrentBranch)

		if branchExists {
			branch := e.GetBranch(snapshot.CurrentBranch)
			// If we are already on this branch, checkout might not update the working directory
			// after we've updated the ref. Use reset --hard to be sure.
			current, _ := e.git.GetCurrentBranch(ctx)
			if current == branch.Name() {
				if err := e.git.HardReset(ctx, "HEAD"); err != nil {
					return fmt.Errorf("failed to reset working directory: %w", err)
				}
			} else if err := e.git.CheckoutBranchPreservingIgnored(ctx, branch.Name()); err != nil {
				return errors.Join(refreshErr, fmt.Errorf("refs restored but failed to check out %s: %w", branch.Name(), err))
			}
			e.currentBranch = snapshot.CurrentBranch
		} else {
			// Branch was deleted, switch to trunk
			// Access trunk directly while holding the lock (avoid deadlock from e.Trunk() trying to acquire RLock)
			trunkBranch := NewBranch(e.trunk, e)
			if err := e.git.CheckoutBranchPreservingIgnored(ctx, trunkBranch.Name()); err != nil {
				return fmt.Errorf("failed to checkout trunk after restore: %w", err)
			}
			e.currentBranch = e.trunk
		}
	}

	return refreshErr
}
