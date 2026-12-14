package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/getstackit/stackit/internal/git"
)

// gitOperations promotes only the methods that the engine delegates unchanged.
// Keep the full runner private so callers cannot bypass engine state updates.
type gitOperations interface {
	gitRepository
	gitDiff
	gitWorkingTree
	gitBranchChanges
	gitStaging
	gitWorktrees
	GitConfig
	GetReflog(ctx context.Context, count int, format string) (string, error)
	PushBranches(ctx context.Context, remote string, specs []git.PushSpec, opts git.PushOptions) git.PushResults
}

type engineGit struct {
	gitOperations
	git      git.Runner
	metadata *git.MetadataStore
}

func bindGit(g git.Runner) engineGit {
	return engineGit{gitOperations: g, git: g, metadata: git.NewMetadataStore(g)}
}

type engineImpl struct {
	repoRoot          string
	trunk             string
	currentBranch     string
	state             *stateCore
	remoteMetaCache   map[string]*git.Meta // branch -> remote metadata (can include non-local branches)
	maxUndoStackDepth int
	// lastSnapshotID names the undo snapshot this engine recorded, so a
	// conflict workflow can bind its rollback to that snapshot rather than to
	// whatever happens to be newest on disk.
	lastSnapshotID string
	maxConcurrency int
	linearStacks   bool
	engineGit
	mu         sync.RWMutex
	worktreeMu sync.Mutex // serializes worktree add/remove/prune to avoid git races on .git/worktrees/

	// Lazy-load gates. sharedLoaded and localLoaded track whether the
	// corresponding metadata batch has been populated into state. Both default
	// to false and are flipped true after the single-shot load runs.
	// The atomic provides a lock-free fast path on the hot accessor path;
	// the sync.Once enforces single-flight semantics across goroutines.
	//
	// ensureSharedLoaded / ensureLocalLoaded must NOT be called while holding
	// e.mu (read or write). They acquire e.mu.Lock() internally to apply the
	// loaded metadata. Callers should ensure the gate is open BEFORE acquiring
	// e.mu for the operation that needs the data.
	sharedLoaded   atomic.Bool
	localLoaded    atomic.Bool
	sharedLoadOnce sync.Once
	localLoadOnce  sync.Once

	// Temporary worktree cleanup tracking.
	tempWorktreeNeedsPrune bool
	tempWorktreePrunedOnce bool

	// Per-request caches for expensive git operations.
	// Key: "base:head" (both are resolved SHAs); value type noted inline.
	diffStatsCache   sync.Map // value: git.DiffSummary, keyed by immutable base/head revisions
	commitCountCache sync.Map // value: int
}

// WorktreeSnapshot holds a deep copy of engine state for initializing worktree engines.
// This avoids the cost of rebuildInternal (which reads all branches + metadata from git)
// since worktrees share .git with the parent and the data is identical.
type WorktreeSnapshot struct {
	Trunk           string
	Branches        []string
	BranchState     BranchStateMap
	ChildrenMap     map[string][]string
	RemoteMetaCache map[string]*git.Meta
	MaxConcurrency  int
	LinearStacks    bool
}

// SnapshotForWorktree creates a deep copy of the engine's mutable state for use in
// worktree sessions. The snapshot is safe to use from another goroutine since all
// maps and slices are deep-copied.
//
// Force-loads both metadata tiers before snapshotting so worktree consumers
// (restack, sync, etc.) get a fully-populated state regardless of the parent
// engine's LoadMode. Without this a snapshot taken from a Lite engine would
// only carry the branch list.
func (e *engineImpl) SnapshotForWorktree() WorktreeSnapshot {
	e.ensureSharedLoaded()
	e.ensureLocalLoaded()

	e.mu.RLock()
	defer e.mu.RUnlock()

	// Deep copy branches slice
	branches := make([]string, len(e.state.branches))
	copy(branches, e.state.branches)

	// Deep copy branchState map
	branchState := make(BranchStateMap, len(e.state.branchState))
	for name, state := range e.state.branchState {
		copied := *state
		branchState[name] = &copied
	}

	// Deep copy childrenMap
	childrenMap := make(map[string][]string, len(e.state.childrenMap))
	for parent, children := range e.state.childrenMap {
		childrenCopy := make([]string, len(children))
		copy(childrenCopy, children)
		childrenMap[parent] = childrenCopy
	}

	// Shallow copy remoteMetaCache — Meta values are treated as immutable
	remoteMetaCache := make(map[string]*git.Meta, len(e.remoteMetaCache))
	maps.Copy(remoteMetaCache, e.remoteMetaCache)

	return WorktreeSnapshot{
		Trunk:           e.trunk,
		Branches:        branches,
		BranchState:     branchState,
		ChildrenMap:     childrenMap,
		RemoteMetaCache: remoteMetaCache,
		MaxConcurrency:  e.maxConcurrency,
		LinearStacks:    e.linearStacks,
	}
}

// WorktreeEngineOptions configures NewEngineForWorktree.
type WorktreeEngineOptions struct {
	// WorktreePath is the root directory of the worktree.
	WorktreePath WorktreePath

	// Snapshot is the parent engine's state snapshot.
	Snapshot WorktreeSnapshot
}

// NewEngineForWorktree creates an engine for a worktree session using a snapshot
// from the parent engine. This skips rebuildInternal since worktrees share .git
// with the parent and the metadata is identical.
func NewEngineForWorktree(ctx context.Context, opts WorktreeEngineOptions) (Engine, error) {
	g := git.NewRunnerWithPath(opts.WorktreePath.String(), nil)

	if err := g.InitDefaultRepo(); err != nil {
		return nil, fmt.Errorf("failed to initialize worktree git repository: %w", err)
	}

	// Sort children for deterministic traversal (snapshot should already be sorted,
	// but ensure consistency)
	for _, children := range opts.Snapshot.ChildrenMap {
		slices.Sort(children)
	}

	e := &engineImpl{
		repoRoot:          opts.WorktreePath.String(),
		trunk:             opts.Snapshot.Trunk,
		state:             newStateCoreFromSnapshot(opts.Snapshot.Branches, opts.Snapshot.BranchState, opts.Snapshot.ChildrenMap),
		remoteMetaCache:   opts.Snapshot.RemoteMetaCache,
		maxUndoStackDepth: 0, // No undo in temporary worktrees
		maxConcurrency:    opts.Snapshot.MaxConcurrency,
		linearStacks:      opts.Snapshot.LinearStacks,
		engineGit:         bindGit(g),
	}

	// Get current branch (1 cheap git call — needed for worktree's HEAD)
	currentBranch, err := g.GetCurrentBranch(ctx)
	if err != nil {
		currentBranch = ""
	}
	e.currentBranch = currentBranch
	e.normalizeCurrentBranchLocked()

	// Worktree snapshots are built only from fully-loaded parent engines (see
	// SnapshotForWorktree), so the worktree engine starts with both gates open.
	e.sharedLoaded.Store(true)
	e.localLoaded.Store(true)

	return e, nil
}

// NewEngine creates a new engine instance
func NewEngine(ctx context.Context, opts Options) (Engine, error) {
	g := opts.Git
	if g == nil {
		g = git.NewRunnerWithPath(opts.RepoRoot, nil)
	}

	if err := g.InitDefaultRepo(); err != nil {
		return nil, fmt.Errorf("failed to initialize git repository: %w", err)
	}

	if opts.RepoRoot == "" {
		return nil, errors.New("repo root must be specified in Options")
	}

	if opts.Trunk == "" {
		return nil, errors.New("trunk must be specified in Options")
	}

	maxDepth := opts.MaxUndoStackDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxUndoStackDepth
	}

	e := &engineImpl{
		repoRoot:          opts.RepoRoot,
		trunk:             opts.Trunk,
		state:             newStateCore(),
		remoteMetaCache:   make(map[string]*git.Meta),
		maxUndoStackDepth: maxDepth,
		maxConcurrency:    opts.MaxConcurrency,
		linearStacks:      opts.LinearStacks,
		engineGit:         bindGit(g),
	}

	if opts.Metadata != nil {
		e.metadata = opts.Metadata
	}
	if opts.Logger != nil {
		g.SetLogger(opts.Logger)
		e.metadata.SetLogger(opts.Logger)
	}

	currentBranch, err := g.GetCurrentBranch(ctx)
	if err != nil {
		currentBranch = ""
	}
	e.currentBranch = currentBranch

	// Bootstrap state based on the requested LoadMode. Modes lighter than Full
	// defer metadata reads until an accessor triggers ensureSharedLoaded or
	// ensureLocalLoaded. All modes need the branches list so navigation
	// commands can validate existence without a metadata read.
	switch opts.LoadMode {
	case LoadModeBranchesOnly:
		if err := e.loadBranchList(ctx); err != nil {
			return nil, fmt.Errorf("failed to load branch list: %w", err)
		}
	case LoadModeShared:
		if err := e.loadBranchList(ctx); err != nil {
			return nil, fmt.Errorf("failed to load branch list: %w", err)
		}
		e.ensureSharedLoaded()
	case LoadModeFull:
		fallthrough
	default:
		// Don't refresh currentBranch here since we just set it
		if err := e.rebuildInternal(ctx, skipCurrentBranchRefresh); err != nil {
			return nil, fmt.Errorf("failed to rebuild engine: %w", err)
		}
	}

	return e, nil
}

// loadBranchList populates only e.state.branches via a single GetAllBranchNames
// call. Used by lighter LoadModes that defer metadata reads.
func (e *engineImpl) loadBranchList(ctx context.Context) error {
	branches, err := e.git.GetAllBranchNames(ctx)
	if err != nil {
		return fmt.Errorf("failed to get branches: %w", err)
	}
	e.mu.Lock()
	e.state.setBranches(branches)
	e.normalizeCurrentBranchLocked()
	e.mu.Unlock()
	return nil
}

// normalizeCurrentBranchLocked realigns e.currentBranch with the casing the ref
// carries in refs/heads. See git.ResolveBranchNameCase for why HEAD and the
// branch list can disagree. Callers must hold e.mu for writing.
func (e *engineImpl) normalizeCurrentBranchLocked() {
	if e.currentBranch == "" {
		return
	}
	e.currentBranch = git.ResolveBranchNameCase(e.currentBranch, e.state.branches)
}

// ensureSharedLoaded reads shared metadata for all known branches and applies
// it to state. Idempotent and goroutine-safe — the actual read runs at most
// once per engine lifetime via sharedLoadOnce. The atomic flag provides a
// lock-free fast path so the common "already loaded" case adds only an
// atomic load to each accessor.
//
// CRITICAL: callers must NOT hold e.mu (read or write) when calling this.
// The function acquires e.mu.Lock() internally to apply the loaded metadata.
func (e *engineImpl) ensureSharedLoaded() {
	if e.sharedLoaded.Load() {
		return
	}
	e.sharedLoadOnce.Do(func() {
		// Snapshot the branches list under a read lock to avoid racing with
		// concurrent mutations (e.g. CreateAndCheckoutBranch).
		e.mu.RLock()
		branches := slices.Clone(e.state.branches)
		trunk := e.trunk
		e.mu.RUnlock()

		allMeta, _ := e.batchReadMetadata(branches)

		e.mu.Lock()
		// A concurrent rebuild may have already published newer metadata.
		if !e.sharedLoaded.Load() {
			e.state.applySharedMetadata(trunk, branches, allMeta)
			e.sharedLoaded.Store(true)
		}
		e.mu.Unlock()
	})
}

func (e *engineImpl) ensureBranchSharedLoaded(branchName string) {
	if e.sharedLoaded.Load() {
		return
	}

	e.mu.RLock()
	if e.state.branchState.HasByName(branchName) {
		e.mu.RUnlock()
		return
	}
	branchExists := slices.Contains(e.state.branches, branchName)
	e.mu.RUnlock()
	if !branchExists {
		return
	}

	meta, err := e.readMetadata(branchName)
	if err != nil || meta == nil {
		return
	}
	parent := meta.GetParentBranchName()
	if parent == nil || *parent == branchName {
		return
	}

	e.mu.Lock()
	if !e.state.branchState.HasByName(branchName) {
		e.state.updateBranchStateFromMeta(branchName, meta)
	}
	e.mu.Unlock()
}

// ensureLocalLoaded reads local metadata for all known branches and applies
// the Frozen flag to state. Same locking contract as ensureSharedLoaded.
//
// Load shared state first because its initial fill replaces branchState.
func (e *engineImpl) ensureLocalLoaded() {
	if e.localLoaded.Load() {
		return
	}
	e.ensureSharedLoaded()
	e.localLoadOnce.Do(func() {
		e.mu.RLock()
		branches := slices.Clone(e.state.branches)
		e.mu.RUnlock()

		allLocalMeta := e.batchReadLocalMetadata(branches)

		e.mu.Lock()
		if !e.localLoaded.Load() {
			e.state.applyLocalMetadata(allLocalMeta)
			e.localLoaded.Store(true)
		}
		e.mu.Unlock()
	})
}

// Reset clears all branch metadata and rebuilds with new trunk
func (e *engineImpl) Reset(ctx context.Context, newTrunkName string) error {
	metadataRefs, err := e.metadata.ListMetadata(ctx)
	if err != nil {
		return fmt.Errorf("failed to get metadata refs: %w", err)
	}

	if len(metadataRefs) > 0 {
		refNames := make([]string, 0, len(metadataRefs))
		for branchName := range metadataRefs {
			refNames = append(refNames, git.MetadataRefName(branchName))
		}
		if err := e.git.DeleteRefs(ctx, refNames...); err != nil {
			return fmt.Errorf("failed to delete metadata refs: %w", err)
		}
	}

	return e.rebuildWithTrunk(ctx, newTrunkName)
}

// readState returns the cached BranchState for a branch by name, or nil if
// the branch is unknown to the engine. This is the single chokepoint for
// branch-state reads inside the engine — every accessor that needs to inspect
// scope, lock, parent, type, or frozen state goes through here so future
// lazy-load work has one place to insert the gate.
//
// The caller is responsible for holding e.mu (read or write) for the duration
// of the read; this helper does NOT acquire the lock. Many callers compose
// multiple state reads under a single lock and need that consistency.
func (e *engineImpl) readState(name string) *BranchState {
	return e.state.branchState.GetByName(name)
}

// Rebuild reloads branch cache with new trunk
func (e *engineImpl) Rebuild(ctx context.Context, newTrunkName string) error {
	return e.rebuildWithTrunk(ctx, newTrunkName)
}

// RebuildBranches refreshes cached state for only the named branches, re-reading
// their shared + local metadata and merging the result into the existing graph.
// Unlike Rebuild it does not list every branch in the repo or re-read every
// branch's metadata — use it after an operation that rewrote history or metadata
// on a known set of branches (e.g. absorb) and left the rest of the graph alone.
//
// Because it merges rather than resets, it forces a full load first: a scoped
// merge into a partially-loaded state would look complete while silently
// omitting the untouched branches. It does not change the trunk, the branch
// list, or the current branch — callers that add/remove branches or move HEAD
// must use Rebuild. A named branch whose metadata no longer marks it tracked is
// dropped from state, mirroring what a full rebuild would conclude.
func (e *engineImpl) RebuildBranches(branchNames []string) error {
	if len(branchNames) == 0 {
		return nil
	}

	// The merge layers onto the complete graph, so both tiers must be loaded
	// before we take the write lock (ensure* must not run under e.mu).
	e.ensureSharedLoaded()
	e.ensureLocalLoaded()

	// Invalidate the metadata cache so the re-reads below observe writes made by
	// the operation that just ran (e.g. absorb's raw cherry-pick/reset), not a
	// stale pre-operation snapshot.
	e.metadata.ClearMetadataCache()

	allMeta, _ := e.batchReadMetadata(branchNames)
	allLocalMeta := e.batchReadLocalMetadata(branchNames)

	e.mu.Lock()
	defer e.mu.Unlock()

	for _, name := range branchNames {
		if name == e.trunk {
			continue // Trunk is never tracked.
		}

		meta := allMeta[name]
		if meta == nil || meta.GetParentBranchName() == nil || *meta.GetParentBranchName() == name {
			// No parent metadata (untracked, deleted, or self-parenting) → drop,
			// matching applySharedMetadata's skip-then-absent behavior.
			//
			// removeBranch also deletes this branch's own child edges, but a full
			// rebuild would keep them: applySharedMetadata derives childrenMap from
			// every branch's parent metadata, so children that still name this
			// branch as their parent survive the drop. Preserve them.
			children := e.state.childrenMap[name]
			e.state.removeBranch(name)
			if len(children) > 0 {
				e.state.childrenMap[name] = children
			}
			continue
		}

		e.state.updateBranchStateFromMeta(name, meta)
		if lm := allLocalMeta[name]; lm != nil {
			e.state.updateBranchStateFromLocalMeta(name, lm)
		}
	}

	return nil
}
