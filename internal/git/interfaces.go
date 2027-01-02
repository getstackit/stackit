package git

import (
	"context"
)

// RepositoryReader provides read access to repository configuration and state.
type RepositoryReader interface {
	GetRemote(ctx context.Context) string
	GetConfig(ctx context.Context, key string) (string, error)
	GetConfigAll(key string) ([]string, error)
	RepoRoot() string
	DiscoverRepoRoot() (string, error)
	// GetGitCommonDir returns the path to the shared .git directory.
	// For regular repos this is the same as .git, but for worktrees it returns
	// the main repository's .git directory (where config is stored).
	GitCommonDir() (string, error)
	IsInsideRepo() bool
	GetUserName(ctx context.Context) (string, error)
	GetRepoInfo(ctx context.Context) (RemoteRepository, error)
}

// RepositoryWriter provides write access to repository configuration.
type RepositoryWriter interface {
	InitDefaultRepo() error
	SetConfig(key, value string) error
	AddConfigValue(key, value string) error
	EnsureMetadataRefspecConfigured(ctx context.Context) error
	EnsureStackMetaRefspecConfigured(ctx context.Context) error
}

// RemoteOperations handles interaction with remote repositories.
type RemoteOperations interface {
	FetchRemoteShas(ctx context.Context, remote string) (RemoteBranchSHAs, error)
	FindRemoteBranch(ctx context.Context, remote string) (string, error)
	PushBranches(ctx context.Context, remote string, specs []PushSpec, opts PushOptions) PushResults
	PullBranch(ctx context.Context, remote, branchName string) (PullResult, error)
	UpdateBranchFromRemote(ctx context.Context, remote, branchName string) (PullResult, error)
	FetchRefs(ctx context.Context, remote string, refspecs ...string) error
	PushMetadataRefs(ctx context.Context, branches []string) error
	FetchMetadataRefs(ctx context.Context) error
	DeleteRemoteMetadataRefs(ctx context.Context, branches ...string) error
	TestRemoteRefCompatibility(ctx context.Context) error
	PushStackMetaRefs(ctx context.Context, stackIDs []string) error
	FetchStackMetaRefs(ctx context.Context) error
	DeleteRemoteStackMetaRefs(ctx context.Context, stackIDs []string) error
}

// BranchReader provides read access to branch information.
type BranchReader interface {
	GetCurrentBranch(ctx context.Context) (string, error)
	GetAllBranchNames(ctx context.Context) ([]string, error)
	GetCurrentBranchOrSHA(ctx context.Context) (string, error)
}

// BranchWriter handles branch lifecycle operations.
type BranchWriter interface {
	CheckoutBranch(ctx context.Context, branchName string) error
	CheckoutBranchPreservingIgnored(ctx context.Context, branchName string) error
	CheckoutBranchForce(ctx context.Context, branchName string) error
	CheckoutDetached(ctx context.Context, revision string) error
	CreateAndCheckoutBranch(ctx context.Context, branchName string) error
	CreateBranch(ctx context.Context, branchName, startPoint string) error
	CreateBranchForce(ctx context.Context, branchName, revision string) error
	DeleteBranch(ctx context.Context, branchName string) error
	RenameBranch(ctx context.Context, oldName, newName string) error
	UpdateBranchRef(ctx context.Context, branchName, revision string) error
	// UpdateBranchRefCAS moves a branch only if it still names
	// update.ExpectedOld. Callers that prepared commits from a detached
	// snapshot use this to avoid overwriting concurrent work from another
	// worktree.
	UpdateBranchRefCAS(ctx context.Context, update BranchRefUpdate) error
}

// CommitReader provides read access to commit and revision information.
type CommitReader interface {
	ReadRevisions(ctx context.Context, refs ...string) ReadResults[string]
	ReadCommitInfo(ctx context.Context, refs ...string) ReadResults[CommitInfo]
	ReadCommitRanges(ctx context.Context, ranges ...RevRange) ReadResults[[]CommitMetadata]
	ReadCommitNodes(ctx context.Context, ranges ...RevRange) ReadResults[[]CommitNode]
	ReadCommits(ctx context.Context, refs ...string) ReadResults[CommitMetadata]
	ReadAncestry(ctx context.Context, ranges ...RevRange) ReadResults[bool]
	ReadCommitCounts(ctx context.Context, ranges ...RevRange) ReadResults[int]
	GetRecentCommits(ctx context.Context, branchName string, count int) ([]RecentCommit, error)
	GetRecentCommitsInRange(ctx context.Context, revRange string) ([]RecentCommit, error)
	GetCommitTemplate(ctx context.Context) (string, error)
}

// DiffOperations provides access to diff and comparison operations.
type DiffOperations interface {
	GetMergeBase(ctx context.Context, rev1, rev2 string) (string, error)
	IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error)
	IsMerged(ctx context.Context, branchName, target string) (bool, error)
	IsSquashMerged(ctx context.Context, branchName, target string, cache *SquashMergeCache) (bool, error)
	GetMergedBranches(ctx context.Context, target string) (map[string]bool, error)
	ReadDiffs(ctx context.Context, mode DiffReadMode, ranges ...RevRange) ReadResults[DiffSummary]
	ShowDiff(ctx context.Context, rr RevRange, format DiffFormat) (string, error)
	ShowCommits(ctx context.Context, rr RevRange, format CommitLogFormat) (string, error)
	GetStagedDiff(ctx context.Context, files ...string) (string, error)
	GetUnstagedDiff(ctx context.Context, files ...string) (string, error)
	// GetUnstagedDiffBinary is like GetUnstagedDiff but includes full binary
	// content (`git diff --binary`) so the result can be reapplied with
	// `git apply`.
	GetUnstagedDiffBinary(ctx context.Context, files ...string) (string, error)
	// GetDiffBetween returns the raw diff between two refs, without color codes.
	// This is suitable for parsing into hunks.
	GetDiffBetween(ctx context.Context, rr RevRange, files ...string) (string, error)
	ReadCommitPatches(ctx context.Context, commits ...CommitNode) (map[string]string, error)
}

// StagingOperations handles staging area operations.
type StagingOperations interface {
	StageAll(ctx context.Context) error
	StagePatch(ctx context.Context) error
	StageTracked(ctx context.Context) error
	StageChanges(ctx context.Context, opts StagingOptions) error
	HasStagedChanges(ctx context.Context) (bool, error)
	HasUnstagedChanges(ctx context.Context) (bool, error)
	HasUntrackedFiles(ctx context.Context) (bool, error)
	GetUntrackedFiles(ctx context.Context) ([]string, error)
	PreviewStagedHunks(ctx context.Context, opts StagingOptions) ([]Hunk, error)
	ParseStagedHunks(ctx context.Context) ([]Hunk, error)
	StageHunks(ctx context.Context, hunks []Hunk) error
	UnstageAll(ctx context.Context) error
}

// CommitWriter handles commit creation and modification.
type CommitWriter interface {
	Commit(ctx context.Context, message string, verbose int, noVerify bool) error
	CommitWithOptions(ctx context.Context, opts CommitOptions) error
	CommitAmendNoEdit(ctx context.Context) error
}

// RebaseOperations handles rebase operations.
type RebaseOperations interface {
	Rebase(ctx context.Context, spec RebaseSpec) (RebaseOutcome, error)
	RebaseContinue(ctx context.Context) (RebaseOutcome, error)
	RebaseContinueNoEdit(ctx context.Context) (RebaseOutcome, error)
	RebaseAbort(ctx context.Context) error
	InteractiveRebase(ctx context.Context, onto string) error
	IsRebaseInProgress(ctx context.Context) bool
	GetRebaseHead(ctx context.Context) (string, error)
	CheckRebaseInProgress(ctx context.Context) error
}

// MergeOperations handles merge operations.
type MergeOperations interface {
	MergeBranches(ctx context.Context, branches []string, opts MergeOptions) error
	IsMergeInProgress(ctx context.Context) bool
	MergeAbort(ctx context.Context) error
	GetUnmergedFiles(ctx context.Context) ([]string, error)
}

// CherryPickOperations handles cherry-pick operations.
type CherryPickOperations interface {
	CherryPick(ctx context.Context, commitSHA, onto string) (string, error)
	CherryPickSimple(ctx context.Context, commitSHA string) error
	CherryPickAbort(ctx context.Context) error
}

// StashOperations handles stash operations.
type StashOperations interface {
	SaveAbsorbStash(ctx context.Context, ref, message, exclude string) (string, error)
	StashPush(ctx context.Context, message string) (string, error)
	SaveSplit(ctx context.Context, marker string) (SplitSelection, error)
	StashDrop(ctx context.Context, ref string) error
	StashPop(ctx context.Context) error
	RestoreSplit(ctx context.Context, saved SplitSelection) error
	StashCreate(ctx context.Context, message string) (StashCapture, error)
	RestoreIntentToAdd(ctx context.Context, paths []string) error
	StashApplyRef(ctx context.Context, ref string, mode StashApplyMode) error
	CaptureUntracked(ctx context.Context, message string) (string, error)
	RestoreUntracked(ctx context.Context, commitSHA string) (int, error)
	ListStash(ctx context.Context) (string, error)
}

// ResetOperations handles reset operations.
type ResetOperations interface {
	HardReset(ctx context.Context, revision string) error
	ResetMerge(ctx context.Context, revision string) error
	SoftReset(ctx context.Context, revision string) error
	MixedReset(ctx context.Context, revision string) error
}

// PathOperations handles file path operations.
type PathOperations interface {
	CheckoutPaths(ctx context.Context, branch string, paths []string) error
	RemovePaths(ctx context.Context, paths []string) error
}

// PatchOperations handles patch operations.
type PatchOperations interface {
	ApplyPatch(ctx context.Context, patchFile string, mode PatchApplyMode) error
	// ApplyPatchToWorktree applies a patch (read from stdin) to the working
	// tree only, never the index. It applies atomically or fails leaving the
	// working tree untouched, so it can never write conflict markers.
	ApplyPatchToWorktree(ctx context.Context, patch string) error
}

// WorktreeOperations handles worktree management.
type WorktreeOperations interface {
	AddWorktree(ctx context.Context, path WorktreePath, branch string, detach WorktreeDetachMode) error
	AddWorktreeWithOptions(ctx context.Context, path WorktreePath, branch string, detach WorktreeDetachMode, checkout WorktreeCheckoutMode) error
	RemoveWorktree(ctx context.Context, path WorktreePath) error
	ForceRemoveWorktree(ctx context.Context, path WorktreePath) error
	ListWorktrees(ctx context.Context) (WorktreeList, error)
	PruneWorktrees(ctx context.Context) error
	GetWorktreePathForBranch(ctx context.Context, branchName string) (WorktreePath, error)
	GetWorktreeCurrentBranch(ctx context.Context, worktreePath WorktreePath) (string, error)
	ResetWorktreeWorkingDir(ctx context.Context, worktreePath WorktreePath) error
	WorktreeHasUncommittedChanges(ctx context.Context, worktreePath WorktreePath) (bool, error)
	WorktreeHasEditsBlockingRestore(ctx context.Context, worktreePath WorktreePath) (bool, error)
	WorktreeHasTrackedChanges(ctx context.Context, worktreePath WorktreePath) (bool, error)
	// WorktreeResetBlocker reports why resetting worktreePath to incomingRev
	// would destroy work, or "" when it is safe.
	WorktreeResetBlocker(ctx context.Context, worktreePath WorktreePath, incomingRev string) string
	// ListIgnoredFiles returns repository-relative paths that Git currently
	// classifies as ignored in the requested worktree.
	ListIgnoredFiles(ctx context.Context, worktreePath WorktreePath) ([]string, error)
}

// WorktreeRegistryOperations handles stackit-managed worktree tracking (local-only refs).
type WorktreeRegistryOperations interface {
	ReadWorktreeMeta(ctx context.Context, stackRoot string) (*WorktreeMeta, error)
	WriteWorktreeMeta(ctx context.Context, stackRoot string, meta *WorktreeMeta) error
	DeleteWorktreeMeta(ctx context.Context, stackRoot string) error
	ListWorktreeMetas(ctx context.Context) (map[string]*WorktreeMeta, error)
	ListWorktreeRegistrations(ctx context.Context) (map[string]WorktreeRegistration, error)
}

// StatusOperations provides repository status information.
type StatusOperations interface {
	ReadWorktreeStatus(ctx context.Context) (WorktreeStatus, error)
	GetStatusPorcelain(ctx context.Context) (string, error)
	GetReflog(ctx context.Context, count int, format string) (string, error)
	HasUncommittedChanges(ctx context.Context) bool
}

// RefOperations provides low-level reference operations.
type RefOperations interface {
	GetUntrackedFilesIn(ctx context.Context, worktreePath WorktreePath) ([]string, error)
	TreeContainsAnyPath(ctx context.Context, rev string, paths []string) (collides, known bool)
	UpdateRefs(ctx context.Context, updates []RefUpdate, reflogMessage string) error
	// CheckRefUpdates prepares the same transaction as UpdateRefs and then discards it.
	CheckRefUpdates(ctx context.Context, updates []RefUpdate) error
	DeleteRefs(ctx context.Context, refNames ...string) error
	DeleteRefsWithChecks(ctx context.Context, updates []RefUpdate) error
	BranchesContaining(ctx context.Context, revision string) ([]RefUpdate, error)
	VerifyRef(ctx context.Context, refName string) error
	RefGeneration(ref string) uint64
	ListRefs(ctx context.Context, prefix string) (map[string]string, error)
	// RefDecorations returns local branch and tag refs grouped by the commit SHA
	// they point at, dereferencing annotated tags to the wrapped commit.
	RefDecorations(ctx context.Context) (map[string][]RefDecoration, error)
}

// ObjectOperations provides low-level Git object operations.
type ObjectOperations interface {
	// CreateBlobs writes one or many blobs, returning SHAs in input order.
	CreateBlobs(ctx context.Context, contents ...string) ([]string, error)
	ReadObjects(ctx context.Context, refs ...string) (map[string]BatchObject, error)
}
