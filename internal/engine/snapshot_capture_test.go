package engine_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
)

func TestStackSnapshotCapture(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := makeStackForLoadModeTest(t)
	b := s.Engine.GetBranch("b")
	require.NoError(t, s.Engine.SetScope(ctx, b, engine.NewScope("original")))
	_, err := s.Engine.SetFrozen(ctx, engine.BranchesOf(b), engine.BranchFrozen)
	require.NoError(t, err)
	require.NoError(t, s.Engine.UpsertPrInfo(ctx, b, engine.NewPrInfo(engine.PrInfoFields{Number: new(git.PRNumber(42))})))

	eng := newEngineWithMode(t, s.Scene.Dir, engine.LoadModeBranchesOnly)
	old := eng.StackSnapshot(ctx, engine.SortStrategySmart)
	require.NoError(t, eng.SetScope(ctx, eng.GetBranch("b"), engine.NewScope("changed")))
	changed := eng.StackSnapshot(ctx, engine.SortStrategySmart)
	require.Greater(t, changed.Generation(), old.Generation())
	c, _ := changed.Branch("c")
	require.Equal(t, "changed", c.Scope.String())

	require.NoError(t, eng.Rebuild(ctx, "b"))
	fresh := eng.StackSnapshot(ctx, engine.SortStrategySmart)
	require.Greater(t, fresh.Generation(), changed.Generation())
	require.Equal(t, "b", fresh.TrunkName())
	require.Equal(t, "c", fresh.StackRoot("c"))

	require.Equal(t, "main", old.TrunkName())
	require.Equal(t, "c", old.CurrentBranch())
	require.Equal(t, "a", old.StackRoot("c"))
	original, ok := old.Branch("b")
	require.True(t, ok)
	require.True(t, original.Frozen)
	require.Equal(t, "original", original.ExplicitScope.String())
	require.NotEmpty(t, original.ParentBranchRevision)
	require.Equal(t, git.PRNumber(42), *original.PRInfo().Number())
}

// Pause the first display read after resolving its tips. The watcher must
// be able to finish a rebuild before that read returns.
type pausedTipReader struct {
	git.Runner
	pause   atomic.Bool
	started chan struct{}
	resume  chan struct{}
}

func (r *pausedTipReader) ReadRevisions(ctx context.Context, names ...string) git.ReadResults[string] {
	result := r.Runner.ReadRevisions(ctx, names...)
	if r.pause.CompareAndSwap(true, false) {
		close(r.started)
		select {
		case <-r.resume:
		case <-ctx.Done():
		}
	}
	return result
}

func TestDisplaySnapshotRetriesConcurrentRebuild(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := makeStackForLoadModeTest(t)
	g := &pausedTipReader{
		Runner:  git.NewRunnerWithPath(s.Scene.Dir, nil),
		started: make(chan struct{}),
		resume:  make(chan struct{}),
	}
	eng, err := engine.NewEngine(ctx, engine.Options{Git: g, RepoRoot: s.Scene.Dir, Trunk: "main"})
	require.NoError(t, err)
	g.pause.Store(true)
	result := make(chan engine.DisplaySnapshot, 1)
	go func() { result <- eng.SnapshotForDisplay(ctx, engine.SortStrategySmart) }()
	select {
	case <-g.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	s.Checkout("a").CommitChange("advance.txt", "move parent")
	require.NoError(t, eng.Rebuild(ctx, "main"))
	close(g.resume)

	snapshot := <-result
	require.NoError(t, ctx.Err())
	require.Equal(t, "a", snapshot.CurrentBranch())
	require.True(t, snapshot.NeedsRestack("b"))
}
