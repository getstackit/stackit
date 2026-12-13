package stackview

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

type viewReader struct {
	engine.DisplayReader
	github.ChecksReader
	displayReads []engine.BranchNames
	checkReads   []engine.BranchNames
}

func (r *viewReader) ReadDisplayBranches(_ context.Context, _ engine.DisplaySnapshot, names engine.BranchNames) map[string]engine.BranchDisplay {
	r.displayReads = append(r.displayReads, names.Clone())
	return map[string]engine.BranchDisplay{
		"a": {Commits: git.Commits{{SHA: "head", Parents: []string{"base"}}}},
	}
}

func (r *viewReader) BatchGetPRChecksStatus(_ context.Context, names []string) (github.ChecksByBranch, error) {
	r.checkReads = append(r.checkReads, slices.Clone(names))
	return github.ChecksByBranch{
		"anchor": {Author: "owner"},
		"a":      {Checks: []github.CheckDetail{{Name: "lint"}}},
	}, nil
}

func TestView(t *testing.T) {
	t.Parallel()
	snapshot := engine.DisplaySnapshot{StackSnapshot: engine.NewStackSnapshot("main", "a", []engine.BranchSnapshot{
		{Name: "main"},
		{Name: "anchor", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor},
		{Name: "a", Parent: "anchor"},
		{Name: "b", Parent: "a"},
		{Name: "other", Parent: "main"},
		{Name: "untracked"},
	}, engine.SortStrategyAlphabetical)}
	local, ok := ForStacks(snapshot, "")
	require.True(t, ok)
	reader := &viewReader{}
	stacks := local.WithDetails(t.Context(), reader, reader).Stacks()
	want := []engine.BranchNames{{"anchor", "a", "b", "other"}}
	require.Equal(t, want, reader.displayReads)
	require.Equal(t, want, reader.checkReads)
	require.Len(t, stacks, 2)
	require.Empty(t, local.Stacks()[0].Owner())
	require.Equal(t, "owner", stacks[0].Owner())
	rows := slices.Collect(stacks[0].Branches())
	require.Len(t, rows, 2)
	require.True(t, rows[0].IsCurrent)
	require.Empty(t, rows[0].Parent)
	require.Equal(t, 1, rows[0].Depth)

	rows[0].Children[0] = "changed"
	rows[0].Checks.Checks[0].Name = "changed"
	rows[0].Commits[0].Parents[0] = "changed"
	rows[0].Commits[0].SHA = "changed"
	again := slices.Collect(stacks[0].Branches())[0]
	require.Equal(t, "b", again.Children[0])
	require.Equal(t, "lint", again.Checks.Checks[0].Name)
	require.Equal(t, "base", again.Commits[0].Parents[0])
	require.Equal(t, "head", again.Commits[0].SHA)

	selected, ok := ForBranches(snapshot, "a")
	require.True(t, ok)
	a := selected.WithDetails(t.Context(), reader, nil).Branches()[0]
	require.Equal(t, "anchor", a.Parent)
	require.Equal(t, 2, a.Depth)
	require.Nil(t, a.Checks)
	require.Equal(t, engine.BranchNames{"a"}, reader.displayReads[1])
	require.Len(t, reader.checkReads, 1)

	_, ok = ForStacks(snapshot, "a")
	require.False(t, ok)
	for _, name := range []string{"main", "missing", "untracked"} {
		_, ok = ForBranches(snapshot, name)
		require.False(t, ok)
	}
}

func TestStackInfoLabel(t *testing.T) {
	t.Parallel()
	info := StackInfo{RootBranch: "a", AllBranches: engine.BranchNames{"a"}, Scope: engine.NewScope("feature")}
	require.Equal(t, "a (1 branch, scope: feature)", info.Label())
	info.Scope = engine.Empty()
	require.Equal(t, "a (1 branch)", info.Label())
}
