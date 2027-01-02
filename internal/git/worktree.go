package git

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// WorktreeRefPrefix is the prefix for Git refs where worktree metadata is stored (local-only)
const WorktreeRefPrefix = "refs/stackit/worktrees/"

// WorktreeRefName returns the full ref name for a stack root's worktree registration.
func WorktreeRefName(stackRoot string) string {
	return WorktreeRefPrefix + stackRoot
}

// WorktreePathRefPrefix is a reverse index from canonical worktree path to
// its anchor registration. Keeping this alongside WorktreeRefPrefix lets a
// single update-ref transaction enforce both directions of the ownership
// invariant.
const WorktreePathRefPrefix = "refs/stackit/worktree-paths/"

// WorktreePath is the root directory of a physical Git checkout: the main
// working tree or a linked worktree. Keeping it distinct from plain strings
// stops a worktree location from being confused with a branch name, a
// repository-relative file path, or an arbitrary directory at call sites.
type WorktreePath string

func (p WorktreePath) String() string { return string(p) }

// WorktreeName identifies a Stackit-managed worktree's user-facing name.
type WorktreeName string

func (n WorktreeName) String() string { return string(n) }

func worktreePathRef(path WorktreePath) string {
	if canonicalPath, err := CanonicalWorktreePath(path); err == nil {
		path = canonicalPath
	}
	hash := sha256.Sum256([]byte(path))
	return fmt.Sprintf("%s%x", WorktreePathRefPrefix, hash)
}

// CanonicalWorktreePath returns an absolute path with every existing path
// component resolved. It deliberately resolves the deepest existing ancestor
// instead of requiring the final worktree directory to exist: registration
// happens after creation but unregistering often happens after removal. Using
// the same canonical spelling in both cases keeps the reverse registration
// ref addressable through symlinked bases such as /tmp on macOS.
func CanonicalWorktreePath(path WorktreePath) (WorktreePath, error) {
	absPath, err := filepath.Abs(path.String())
	if err != nil {
		return "", err
	}

	for existing := absPath; ; existing = filepath.Dir(existing) {
		resolvedPath, evalErr := filepath.EvalSymlinks(existing)
		if evalErr == nil {
			remainder, relErr := filepath.Rel(existing, absPath)
			if relErr != nil {
				return "", relErr
			}
			return WorktreePath(filepath.Clean(filepath.Join(resolvedPath, remainder))), nil
		}
		if !errors.Is(evalErr, os.ErrNotExist) {
			return "", evalErr
		}
		if parent := filepath.Dir(existing); parent == existing {
			return "", evalErr
		}
	}
}

// Worktree represents a single entry from `git worktree list`.
type Worktree struct {
	Path     WorktreePath
	Branch   string // empty when the worktree is at detached HEAD
	Locked   bool   // Git refuses automatic removal of a locked worktree
	Prunable bool   // Git cannot locate the checkout at its registered path
}

// WorktreeList is the parsed result of one `git worktree list --porcelain`
// invocation. Callers should pass it down per-batch instead of calling
// ListWorktrees per branch — see PathForBranch for the common lookup.
type WorktreeList []Worktree

// IsMainWorktree reports whether worktreePath is the repo's main worktree
// (repoRoot), resolving symlinks on both sides for comparison (e.g. /var vs
// /private/var on macOS).
//
// Only use this when repoRoot is known to be the main working tree. An engine
// constructed inside a temporary worktree reports that worktree as its repo
// root, which makes this answer "no" for the user's actual main checkout —
// prefer WorktreeList.IsMain, which reads the answer from git instead of
// trusting the caller's idea of where the repo lives.
func IsMainWorktree(worktreePath WorktreePath, repoRoot string) bool {
	return SameWorktreePath(worktreePath, WorktreePath(repoRoot))
}

// SameWorktreePath compares two checkout directories, resolving symlinks.
func SameWorktreePath(a, b WorktreePath) bool {
	equal, known := samePath(a.String(), b.String())
	return known && equal
}

// samePath reports whether two paths name the same directory, and whether that
// question could be answered at all. Resolving symlinks on both sides matters
// on macOS, where /var and /private/var name the same place.
//
// The second return value exists because callers guard destructive operations
// with this: previously both EvalSymlinks errors were discarded, so two
// unresolvable paths yielded "" == "" and compared equal. Reporting "could not
// tell" lets each caller pick the safe answer for its own operation.
func samePath(a, b string) (equal, known bool) {
	resolvedA, errA := filepath.EvalSymlinks(a)
	resolvedB, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return false, false
	}
	return resolvedA == resolvedB, true
}

// MainPath returns the main working tree's path. `git worktree list` always
// reports the main worktree first and linked worktrees after it, so the first
// entry is authoritative regardless of which worktree the command ran from.
func (l WorktreeList) MainPath() WorktreePath {
	if len(l) == 0 {
		return ""
	}
	return l[0].Path
}

// IsMain reports whether path is the repo's main working tree, which can never
// be removed with `git worktree remove`.
//
// Prefer this over IsMainWorktree for removal guards. IsMainWorktree compares
// against whatever the caller believes the repo root to be, and an engine built
// inside a temporary worktree believes it is that worktree — so the main
// checkout does not match, the guard passes, and git is asked to remove the
// user's working tree.
//
// Uncertainty resolves to true: with no list to compare against, or paths that
// cannot be resolved, the caller must not proceed to remove.
func (l WorktreeList) IsMain(path WorktreePath) bool {
	main := l.MainPath()
	if main == "" {
		return true
	}
	equal, known := samePath(path.String(), main.String())
	if !known {
		return true
	}
	return equal
}

// PathForBranch returns the worktree path where branchName is checked out,
// or "" if no worktree currently has it.
func (l WorktreeList) PathForBranch(branchName string) WorktreePath {
	for _, w := range l {
		if w.Branch == branchName {
			return w.Path
		}
	}
	return ""
}

// Paths returns just the worktree paths.
func (l WorktreeList) Paths() []WorktreePath {
	out := make([]WorktreePath, len(l))
	for i, w := range l {
		out[i] = w.Path
	}
	return out
}

func (r *runner) ensureRefBranchesNotCheckedOut(ctx context.Context, refNames []string) error {
	branchNames := make([]string, 0, len(refNames))
	for _, refName := range refNames {
		if branchName, ok := strings.CutPrefix(refName, BranchRefPrefix); ok {
			branchNames = append(branchNames, branchName)
		}
	}
	return r.ensureBranchesNotCheckedOut(ctx, branchNames)
}

func (r *runner) ensureBranchesNotCheckedOut(ctx context.Context, branchNames []string) error {
	if len(branchNames) == 0 {
		return nil
	}
	branchNames = slices.Compact(slices.Sorted(slices.Values(branchNames)))

	worktrees, err := r.ListWorktrees(ctx)
	if err != nil {
		return fmt.Errorf("failed to check worktrees: %w", err)
	}

	for _, worktree := range worktrees {
		if slices.Contains(branchNames, worktree.Branch) {
			return fmt.Errorf("branch %s is checked out in worktree %s", worktree.Branch, worktree.Path)
		}
	}
	return nil
}

// WorktreeMeta represents worktree tracking metadata stored in local Git refs
type WorktreeMeta struct {
	Name         WorktreeName `json:"name,omitempty"` // User-provided name for display (new worktrees only)
	Path         WorktreePath `json:"path"`           // Absolute path to worktree
	AnchorBranch string       `json:"stackRoot"`      // Anchor branch for worktree (JSON: stackRoot for backwards compat)
	CreatedAt    time.Time    `json:"createdAt"`      // When worktree was created
	MainRepoDir  string       `json:"mainRepoDir"`    // Path to main repo (for detection)
}

// WorktreeDetachMode controls whether a new worktree checks out its branch
// normally or at a detached HEAD (`git worktree add --detach`).
type WorktreeDetachMode int

const (
	// WorktreeAttached checks out the branch normally (HEAD attached to it).
	WorktreeAttached WorktreeDetachMode = iota
	// WorktreeDetached adds the worktree at a detached HEAD.
	WorktreeDetached
)

// WorktreeCheckoutMode controls whether a new worktree populates its working
// directory (`git worktree add --no-checkout`).
type WorktreeCheckoutMode int

const (
	// WorktreeCheckoutFiles checks out the working tree files.
	WorktreeCheckoutFiles WorktreeCheckoutMode = iota
	// WorktreeNoCheckout creates the worktree without populating files.
	WorktreeNoCheckout
)

func (r *runner) AddWorktree(ctx context.Context, path WorktreePath, branch string, detach WorktreeDetachMode) error {
	return r.AddWorktreeWithOptions(ctx, path, branch, detach, WorktreeCheckoutFiles)
}

// AddWorktreeWithOptions adds a worktree with additional options
func (r *runner) AddWorktreeWithOptions(ctx context.Context, path WorktreePath, branch string, detach WorktreeDetachMode, checkout WorktreeCheckoutMode) error {
	args := []string{"worktree", gitCmdAdd}
	if detach == WorktreeDetached {
		args = append(args, "--detach")
	}
	if checkout == WorktreeNoCheckout {
		args = append(args, "--no-checkout")
	}
	args = append(args, path.String())
	if branch != "" {
		args = append(args, branch)
	}

	_, err := r.Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("failed to add worktree at %s: %w", path, err)
	}
	return nil
}

func (r *runner) RemoveWorktree(ctx context.Context, path WorktreePath) error {
	_, err := r.Run(ctx, "worktree", "remove", path.String())
	if err != nil {
		return fmt.Errorf("failed to remove worktree at %s: %w", path, err)
	}
	return nil
}

func (r *runner) ForceRemoveWorktree(ctx context.Context, path WorktreePath) error {
	// Git requires --force twice when the worktree is locked, in addition to
	// using it to discard local changes.
	_, err := r.Run(ctx, "worktree", "remove", "--force", "--force", path.String())
	if err != nil {
		return fmt.Errorf("failed to remove worktree at %s: %w", path, err)
	}
	return nil
}

// ListWorktrees returns every working tree registered with the repo,
// including the branch (if any) checked out in each. Callers needing to look
// up many branches should call this once and reuse the result rather than
// invoking git per branch — see WorktreeList.PathForBranch.
func (r *runner) ListWorktrees(ctx context.Context) (WorktreeList, error) {
	// -z is required because worktree paths may legally contain newlines.
	// `git worktree list` only learned it in 2.36, and every caller treats an
	// inspection failure as "no ref move is safe", so on an older git this
	// would otherwise present as commands quietly declining to do anything.
	if err := r.requireGitVersion(ctx, MinimumGitVersion, "git worktree list -z"); err != nil {
		return nil, err
	}
	output, err := r.Run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees: %w", err)
	}

	if output == "" {
		return WorktreeList{}, nil
	}

	var result WorktreeList
	var current Worktree
	flush := func() {
		// Abandoned detached scratch worktrees hold no branch. A registered
		// branch, however, may still be checked out after a plain directory
		// rename. Git marks moved and deleted directories identically.
		if current.Path != "" && (!current.Prunable || current.Branch != "") {
			result = append(result, current)
		}
		current = Worktree{}
	}
	for line := range strings.SplitSeq(output, "\x00") {
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "worktree "):
			flush()
			current.Path = WorktreePath(strings.TrimPrefix(line, "worktree "))
		case strings.HasPrefix(line, "branch "):
			current.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), BranchRefPrefix)
		case line == "locked" || strings.HasPrefix(line, "locked "):
			current.Locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			current.Prunable = true
		}
	}
	flush()
	return result, nil
}

// WorktreeOperationBranches returns the branches Git reserves for a rebase
// or bisect even while worktree list reports detached HEAD. Pass the
// worktree-specific Git directory, not the shared directory of a linked tree.
func WorktreeOperationBranches(gitDir string) ([]string, error) {
	var branches []string
	for _, marker := range []string{"rebase-merge/head-name", "rebase-apply/head-name", "rebase-merge/update-refs", "BISECT_START"} {
		data, err := os.ReadFile(filepath.Join(gitDir, marker))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// Bisect stores a short branch name. Rebase records full refs,
		// interspersed with old and new object IDs for --update-refs.
		if marker == "BISECT_START" {
			branches = append(branches, strings.TrimSpace(string(data)))
			continue
		}
		for line := range strings.Lines(string(data)) {
			if branch, ok := strings.CutPrefix(strings.TrimSpace(line), BranchRefPrefix); ok {
				branches = append(branches, branch)
			}
		}
	}
	return branches, nil
}

// PrunableWorktreeReason explains how to resolve an ambiguous registration.
const PrunableWorktreeReason = "is missing. Run 'git worktree repair <new-path>' if moved, or 'git worktree remove <old-path>' if deleted."

// PruneWorktrees cleans up stale temporary checkouts. Git prunes globally, so
// defer automatic pruning if it would invalidate a potentially live checkout.
func (r *runner) PruneWorktrees(ctx context.Context) error {
	worktrees, err := r.ListWorktrees(ctx)
	if err != nil {
		return err
	}
	for _, wt := range worktrees {
		if wt.Prunable {
			return nil
		}
	}
	_, err = r.Run(ctx, "worktree", "prune")
	if err != nil {
		return fmt.Errorf("failed to prune worktrees: %w", err)
	}
	return nil
}

// ReadWorktreeMeta reads worktree metadata for a stack root from local git refs
func (r *runner) ReadWorktreeMeta(ctx context.Context, stackRoot string) (*WorktreeMeta, error) {
	refName := WorktreeRefName(stackRoot)

	sha, err := r.ReadRevisions(ctx, refName).One()
	if err != nil {
		// If ref doesn't exist, it's not an error, just means no worktree registered
		return nil, nil //nolint:nilerr
	}

	content, err := ObjectContent(r.ReadObjects(ctx, sha))
	if err != nil {
		return nil, fmt.Errorf("failed to read worktree metadata blob %s: %w", sha, err)
	}

	if content == "" {
		return nil, nil
	}

	var meta WorktreeMeta
	if err := json.Unmarshal([]byte(content), &meta); err != nil {
		return nil, fmt.Errorf("failed to unmarshal worktree metadata for %s: %w", stackRoot, err)
	}

	return &meta, nil
}

// WriteWorktreeMeta writes worktree metadata for a stack root to local git refs
func (r *runner) WriteWorktreeMeta(ctx context.Context, stackRoot string, meta *WorktreeMeta) error {
	jsonData, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("failed to marshal worktree metadata: %w", err)
	}

	sha, err := One(r.CreateBlobs(ctx, string(jsonData)))
	if err != nil {
		return fmt.Errorf("failed to create worktree metadata blob: %w", err)
	}

	// Both refs are created only when absent. The forward ref protects one
	// anchor from receiving two registrations; the reverse ref protects one
	// path from being claimed by two anchors. update-ref applies the pair
	// atomically, so a competing registration loses cleanly instead of creating
	// an ambiguous ownership state.
	zeroSHA := strings.Repeat("0", len(sha))
	updates := []RefUpdate{
		{RefName: WorktreeRefName(stackRoot), NewSHA: sha, OldSHA: zeroSHA},
		{RefName: worktreePathRef(meta.Path), NewSHA: sha, OldSHA: zeroSHA},
	}
	if err := r.UpdateRefs(ctx, updates, ""); err != nil {
		return fmt.Errorf("failed to register worktree metadata refs: %w", err)
	}

	return nil
}

// DeleteWorktreeMeta deletes worktree metadata for a stack root
func (r *runner) DeleteWorktreeMeta(ctx context.Context, stackRoot string) error {
	refName := WorktreeRefName(stackRoot)
	sha, err := r.ReadRevisions(ctx, refName).One()
	if err != nil {
		// Preserve DeleteRef's idempotent behavior for absent legacy metadata.
		return r.DeleteRefs(ctx, refName)
	}

	// A metadata blob we cannot read or parse tells us nothing about which
	// reverse path ref to retire, but it must not make the registration
	// undeletable — that would leave remove, detach, prune and sync's orphan
	// cleanup with no way to retire it short of a manual `git update-ref -d`.
	// Drop the forward ref regardless; PruneOrphanedWorktreePathRefs sweeps the
	// reverse claim once this ref is gone.
	meta, err := r.ReadWorktreeMeta(ctx, stackRoot)
	if err != nil {
		meta = nil
	}
	updates := []RefUpdate{{RefName: refName, OldSHA: sha, IsDelete: true}}
	if meta != nil {
		pathRef := worktreePathRef(meta.Path)
		if pathSHA, pathErr := r.ReadRevisions(ctx, pathRef).One(); pathErr == nil {
			if pathSHA == sha {
				updates = append(updates, RefUpdate{RefName: pathRef, OldSHA: sha, IsDelete: true})
			}
		}
	}
	if err := r.UpdateRefs(ctx, updates, ""); err != nil {
		return fmt.Errorf("failed to unregister worktree metadata refs: %w", err)
	}
	return nil
}

// GetWorktreePathForBranch returns the worktree path where a branch is checked out.
// Returns empty string if the branch is not checked out in any worktree.
func (r *runner) GetWorktreePathForBranch(ctx context.Context, branchName string) (WorktreePath, error) {
	worktrees, err := r.ListWorktrees(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to list worktrees: %w", err)
	}
	return worktrees.PathForBranch(branchName), nil
}

// ResetWorktreeWorkingDir resets a worktree's working directory to match HEAD.
// This is used after updating a branch ref to sync the worktree's working directory.
func (r *runner) ResetWorktreeWorkingDir(ctx context.Context, worktreePath WorktreePath) error {
	_, err := r.Run(ctx, "-C", worktreePath.String(), "reset", "--hard", "HEAD")
	if err != nil {
		return fmt.Errorf("failed to reset worktree at %s: %w", worktreePath, err)
	}
	return nil
}

// WorktreeHasUncommittedChanges checks if a worktree has uncommitted changes.
// "Clean" means: no staged, unstaged, or untracked entries — equivalent to
// `git status --porcelain --untracked-files=normal` returning empty output.
func (r *runner) WorktreeHasUncommittedChanges(ctx context.Context, worktreePath WorktreePath) (bool, error) {
	out, err := r.RunRaw(ctx,
		"-C", worktreePath.String(),
		"status", "--porcelain", "--untracked-files=normal",
	)
	if err != nil {
		return false, fmt.Errorf("failed to check status in worktree %s: %w", worktreePath, err)
	}
	return strings.TrimSpace(out) != "", nil
}

// WorktreeHasEditsBlockingRestore checks for edits a snapshot restore could overwrite.
// Abort and undo run without submodule recursion. Ignore edits inside nested
// checkouts, but keep staged gitlinks visible even with ignore=all.
func (r *runner) WorktreeHasEditsBlockingRestore(ctx context.Context, path WorktreePath) (bool, error) {
	status, err := r.RunRaw(ctx, "-C", path.String(), "status", "--porcelain=v2", "-z", "--untracked-files=no", "--ignore-submodules=dirty")
	if err != nil {
		return false, err
	}
	for entry := range strings.SplitSeq(status, "\x00") {
		// Git still reports a nested HEAD at a different commit.
		if entry == "" || strings.HasPrefix(entry, "1 .M SC.. ") {
			continue
		}
		return true, nil
	}
	return false, nil
}

// WorktreeHasTrackedChanges reports whether a worktree has staged or unstaged
// changes to tracked files, ignoring untracked ones — equivalent to
// `git status --porcelain --untracked-files=no` returning empty output.
//
// This is the right question when deciding whether a `git reset --hard` would
// destroy tracked edits. Before resetting, also check untracked collisions
// against the target tree with WorktreeResetBlocker. Use
// WorktreeHasUncommittedChanges when any untracked file should count as dirty.
func (r *runner) WorktreeHasTrackedChanges(ctx context.Context, worktreePath WorktreePath) (bool, error) {
	out, err := r.RunRaw(ctx,
		"-C", worktreePath.String(),
		"status", "--porcelain", "--untracked-files=no",
	)
	if err != nil {
		return false, fmt.Errorf("failed to check tracked status in worktree %s: %w", worktreePath, err)
	}
	return strings.TrimSpace(out) != "", nil
}

// WorktreeHeldError reports a ref move declined because a worktree holding the
// branch would lose work.
//
// This is a hold, not a failure. Callers whose remaining work does not depend on
// the ref move should report it and carry on rather than aborting: refusing to
// fast-forward trunk is no reason to skip branch cleanup and restack. See "Hold
// Trunk Never, Report Holds Always" in .claude/rules/worktree-safety.md.
type WorktreeHeldError struct {
	Branch       string
	WorktreePath WorktreePath
	Reason       string
}

// "move" covers both callers: a fast-forward and a reset both move the branch
// ref out from under whatever worktree has it checked out.
func (e *WorktreeHeldError) Error() string {
	return fmt.Sprintf("refusing to move %s: worktree %s %s", e.Branch, e.WorktreePath, e.Reason)
}

// WorktreeResetBlocker reports why resetting the worktree at worktreePath to
// incomingRev would destroy work, or "" when the reset is safe.
//
// This is the question to ask before moving a ref that some worktree has checked
// out. WorktreeHasUncommittedChanges is the wrong predicate here: it counts
// untracked files as dirty, and refusing on those blocks the ref move for the
// ordinary state of having written a new file and not staged it. See the
// "Hold Trunk Never, Report Holds Always" invariant in
// .claude/rules/worktree-safety.md.
//
// Tracked changes block unconditionally — a reset overwrites them. Untracked
// files block only when one sits at a path incomingRev also contains, the single
// case `git reset --hard` destroys them; that file was never in git, so there is
// no reflog or stash to recover it from. An inspection failure blocks too:
// unknown must never read as safe.
func (r *runner) WorktreeResetBlocker(ctx context.Context, worktreePath WorktreePath, incomingRev string) string {
	tracked, err := r.WorktreeHasTrackedChanges(ctx, worktreePath)
	switch {
	case err != nil:
		if _, statErr := os.Stat(worktreePath.String()); errors.Is(statErr, os.ErrNotExist) {
			return PrunableWorktreeReason
		}
		return fmt.Sprintf("could not be inspected: %v", err)
	case tracked:
		return "has uncommitted changes"
	}

	untracked, err := r.GetUntrackedFilesIn(ctx, worktreePath)
	if err != nil {
		return fmt.Sprintf("its untracked files could not be inspected: %v", err)
	}
	switch collides, known := CheckoutCollision(ctx, r, worktreePath, incomingRev, untracked); {
	case !known:
		return "its untracked files could not be compared against the incoming commit"
	case collides:
		return "an untracked file there would be overwritten (check ignored files too)"
	}
	return ""
}

// ListIgnoredFiles returns every ignored, untracked file in worktreePath as a
// repository-relative path. --exclude-standard ensures this has Git's actual
// ignore semantics, rather than treating a warm-start include file as another
// source of ignored paths.
func (r *runner) ListIgnoredFiles(ctx context.Context, worktreePath WorktreePath) ([]string, error) {
	out, err := r.RunRaw(ctx,
		"-C", worktreePath.String(),
		"ls-files", "--others", "--ignored", "--exclude-standard", "-z",
	)
	if err != nil {
		return nil, fmt.Errorf("list ignored files in worktree %s: %w", worktreePath, err)
	}

	paths := splitNulTerminated(out)
	slices.Sort(paths)
	return paths, nil
}

// GetWorktreeCurrentBranch returns the name of the branch currently checked out in a worktree.
// Returns empty string if the worktree is in detached HEAD state. Real failures
// (worktree missing, repo corruption, context cancellation) are surfaced — git
// uses exit code 1 specifically for "not a symbolic ref" when `-q` is passed,
// reserving 128 (and others) for genuine errors.
func (r *runner) GetWorktreeCurrentBranch(ctx context.Context, worktreePath WorktreePath) (string, error) {
	out, err := r.Run(ctx, "-C", worktreePath.String(), "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		if isExitCode(err, 1) {
			return "", nil
		}
		return "", fmt.Errorf("failed to read HEAD of worktree %s: %w", worktreePath, err)
	}
	return strings.TrimSpace(out), nil
}

// WorktreeRegistration is one entry under WorktreeRefPrefix. Err is set when
// the entry cannot be read or parsed; Meta is nil then.
type WorktreeRegistration struct {
	SHA  string // Object read while checking ownership.
	Meta *WorktreeMeta
	Err  error
}

// ListWorktreeRegistrations lists every worktree registration keyed by stack
// root, reporting unreadable entries instead of skipping them, so ownership
// checks can refuse rather than treat a damaged registration as absent.
func (r *runner) ListWorktreeRegistrations(ctx context.Context) (map[string]WorktreeRegistration, error) {
	refs, err := r.ListRefs(ctx, WorktreeRefPrefix)
	if err != nil {
		return nil, err
	}

	result := make(map[string]WorktreeRegistration, len(refs))
	for refName, sha := range refs {
		stackRoot := strings.TrimPrefix(refName, WorktreeRefPrefix)

		content, err := ObjectContent(r.ReadObjects(ctx, sha))
		if err != nil {
			result[stackRoot] = WorktreeRegistration{Err: fmt.Errorf("failed to read worktree metadata blob %s: %w", sha, err)}
			continue
		}
		if content == "" {
			continue
		}

		var meta WorktreeMeta
		if err := json.Unmarshal([]byte(content), &meta); err != nil {
			result[stackRoot] = WorktreeRegistration{Err: fmt.Errorf("failed to unmarshal worktree metadata for %s: %w", stackRoot, err)}
			continue
		}
		result[stackRoot] = WorktreeRegistration{SHA: sha, Meta: &meta}
	}

	return result, nil
}

// ListWorktreeMetas lists all readable worktree metadata, skipping entries
// that cannot be read. Use ListWorktreeRegistrations where a damaged entry
// must not read as "no worktree".
func (r *runner) ListWorktreeMetas(ctx context.Context) (map[string]*WorktreeMeta, error) {
	registrations, err := r.ListWorktreeRegistrations(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]*WorktreeMeta, len(registrations))
	for stackRoot, registration := range registrations {
		if registration.Err == nil {
			result[stackRoot] = registration.Meta
		}
	}
	return result, nil
}

// CheckoutCollision checks the inventory from GetUntrackedFilesIn. Treat
// collapsed directories as files for a cheap first pass. If one could
// overlap, compare actual files: local cache/draft and incoming cache/new
// can coexist even when the entire cache directory is ignored.
func CheckoutCollision(ctx context.Context, r Runner, root WorktreePath, rev string, paths []string) (collides, known bool) {
	collides, known = r.TreeContainsAnyPath(ctx, rev, paths)
	if !known || !collides || !slices.ContainsFunc(paths, func(p string) bool { return strings.HasSuffix(p, "/") }) {
		return collides, known
	}
	out, err := r.RunRaw(ctx, "-C", root.String(), "ls-files", "--others", "-z")
	if err != nil {
		return false, false
	}
	return r.TreeContainsAnyPath(ctx, rev, splitNulTerminated(out))
}

// TreeContainsAnyPath reports whether rev's tree contains any of paths.
//
// This answers the only question that makes an untracked file unsafe during a
// restack: `git reset --hard` silently overwrites an untracked file whose path
// the incoming commit also contains, and leaves every other untracked file
// alone. Paths are repository-relative.
//
// The second return reports whether the question could be answered at all.
// Callers guard destructive work with this, so "unknown" must not read as "no
// collision".
func (r *runner) TreeContainsAnyPath(ctx context.Context, rev string, paths []string) (collides, known bool) {
	if rev == "" || len(paths) == 0 {
		return false, true
	}

	// List the tree once and intersect it in-process instead of passing the
	// untracked paths as pathspecs. This keeps an arbitrary number of ordinary
	// untracked files from becoming an "unknown" safety result solely because
	// they exceed an argv cap.
	wanted := make(map[string]struct{}, len(paths))
	// An incoming file can replace an entire untracked directory, and an
	// untracked file can obstruct a directory in the incoming tree.
	directories := make(map[string]struct{})
	for _, path := range paths {
		path = strings.TrimSuffix(path, "/")
		wanted[path] = struct{}{}
		for parent := path; strings.Contains(parent, "/"); {
			parent = parent[:strings.LastIndexByte(parent, '/')]
			directories[parent] = struct{}{}
		}
	}

	out, err := r.RunRaw(ctx, "ls-tree", "-r", "-z", "--name-only", rev)
	if err != nil {
		return false, false
	}
	for _, path := range splitNulTerminated(out) {
		if _, ok := directories[path]; ok {
			return true, true
		}
		for {
			if _, ok := wanted[path]; ok {
				return true, true
			}
			slash := strings.LastIndexByte(path, '/')
			if slash < 0 {
				break
			}
			path = path[:slash]
		}
	}
	return false, true
}
