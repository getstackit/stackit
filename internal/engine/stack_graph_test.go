package engine_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestStackGraphOwningTrunk(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"branch1": "main",
			"branch2": "branch1",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)
	branch2 := s.Engine.GetBranch("branch2")

	require.Equal(t, "main", graph.OwningTrunk(branch2, []string{"main"}))
	require.Equal(t, "branch1", graph.OwningTrunk(branch2, []string{"main", "branch1"}))
	require.Equal(t, "branch2", graph.OwningTrunk(branch2, []string{"branch2"}))
	require.Equal(t, "main", graph.OwningTrunk(branch2, []string{"unrelated"}))
}

func TestStackGraphRangeAncestorsExcludeTrunk(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"branch1": "main",
			"branch2": "branch1",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)
	branches := graph.Range(s.Engine.GetBranch("branch2"), engine.StackRange{RecursiveParents: true})

	require.Equal(t, []string{"branch1"}, branches.Names())
	require.False(t, branches.Contains("main"))
}

func TestStackGraphRangeDescendantsOrderParentsFirst(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"stackA":       "main",
			"stackA-child": "stackA",
			"stackB":       "main",
			"stackB-child": "stackB",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)
	branches := graph.Range(s.Engine.Trunk(), engine.StackRange{
		RecursiveChildren: true,
	})

	names := branches.Names()

	require.Len(t, names, 4)
	require.Contains(t, names, "stackA")
	require.Contains(t, names, "stackA-child")
	require.Contains(t, names, "stackB")
	require.Contains(t, names, "stackB-child")

	stackAIdx := slices.Index(names, "stackA")
	stackAChildIdx := slices.Index(names, "stackA-child")
	stackBIdx := slices.Index(names, "stackB")
	stackBChildIdx := slices.Index(names, "stackB-child")

	require.Less(t, stackAIdx, stackAChildIdx, "stackA should come before stackA-child")
	require.Less(t, stackBIdx, stackBChildIdx, "stackB should come before stackB-child")
}

func TestStackGraphFilterPrunesSubtrees(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"a":  "main",
			"a1": "a",
			"b":  "main",
			"b1": "b",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, func(b engine.BranchSnapshot) bool {
		return b.Name != "b"
	})

	branches := graph.Range(s.Engine.Trunk(), engine.StackRange{
		RecursiveChildren: true,
	})

	names := branches.Names()

	require.Contains(t, names, "a")
	require.Contains(t, names, "a1")
	require.NotContains(t, names, "b")
	require.NotContains(t, names, "b1")
}

func TestStackGraphIsLeaf(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"parent": "main",
			"child":  "parent",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)

	t.Run("leaf branch returns true", func(t *testing.T) {
		t.Parallel()
		require.True(t, graph.IsLeaf(s.Engine.GetBranch("child")))
	})

	t.Run("non-leaf branch returns false", func(t *testing.T) {
		t.Parallel()
		require.False(t, graph.IsLeaf(s.Engine.GetBranch("parent")))
	})

	t.Run("trunk with children returns false", func(t *testing.T) {
		t.Parallel()
		require.False(t, graph.IsLeaf(s.Engine.Trunk()))
	})
}

func TestStackGraphCollectBranches(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"a":  "main",
			"a1": "a",
			"a2": "a",
			"b":  "main",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)

	t.Run("collects all descendants depth-first", func(t *testing.T) {
		t.Parallel()
		branches := graph.CollectBranches(s.Engine.GetBranch("a"))
		names := branches.Names()

		require.Len(t, names, 3)
		require.Equal(t, "a", names[0], "root should be first")
		require.Contains(t, names, "a1")
		require.Contains(t, names, "a2")
	})

	t.Run("leaf branch returns only itself", func(t *testing.T) {
		t.Parallel()
		branches := graph.CollectBranches(s.Engine.GetBranch("b"))
		names := branches.Names()

		require.Equal(t, []string{"b"}, names)
	})

	t.Run("collects from trunk", func(t *testing.T) {
		t.Parallel()
		branches := graph.CollectBranches(s.Engine.Trunk())
		names := branches.Names()

		require.Len(t, names, 5)
		require.Equal(t, "main", names[0], "trunk should be first")
	})
}

func TestStackGraphIsRelated(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"a":  "main",
			"a1": "a",
			"b":  "main",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)

	t.Run("parent and child are related", func(t *testing.T) {
		t.Parallel()
		require.True(t, graph.IsRelated(s.Engine.GetBranch("a"), s.Engine.GetBranch("a1")))
	})

	t.Run("child and parent are related (reverse)", func(t *testing.T) {
		t.Parallel()
		require.True(t, graph.IsRelated(s.Engine.GetBranch("a1"), s.Engine.GetBranch("a")))
	})

	t.Run("grandparent and grandchild are related", func(t *testing.T) {
		t.Parallel()
		require.True(t, graph.IsRelated(s.Engine.Trunk(), s.Engine.GetBranch("a1")))
	})

	t.Run("siblings are not related", func(t *testing.T) {
		t.Parallel()
		require.False(t, graph.IsRelated(s.Engine.GetBranch("a"), s.Engine.GetBranch("b")))
	})

	t.Run("cousins are not related", func(t *testing.T) {
		t.Parallel()
		require.False(t, graph.IsRelated(s.Engine.GetBranch("a1"), s.Engine.GetBranch("b")))
	})

	t.Run("same branch is related to itself", func(t *testing.T) {
		t.Parallel()
		require.True(t, graph.IsRelated(s.Engine.GetBranch("a"), s.Engine.GetBranch("a")))
	})
}

func TestStackGraphDepthGroups(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"a":  "main",
			"b":  "main",
			"a1": "a",
			"b1": "b",
			"a2": "a1",
		})

	graph := engine.BuildStackGraph(t.Context(), s.Engine, engine.SortStrategyAlphabetical, nil)

	t.Run("DepthGroups exposes named grouped traversal", func(t *testing.T) {
		t.Parallel()

		groups := graph.DepthGroups()
		require.Len(t, groups, 4)
		require.Equal(t, 0, groups[0].Depth)
		require.Equal(t, []string{"main"}, groups[0].Branches.Names())
		require.Equal(t, 1, groups[1].Depth)
		require.Equal(t, []string{"a", "b"}, groups[1].Branches.Names())
	})

	t.Run("DepthGroupsSeq supports early exit", func(t *testing.T) {
		t.Parallel()

		seen := []int{}
		for group := range graph.DepthGroupsSeq() {
			seen = append(seen, group.Depth)
			if group.Depth == 1 {
				break
			}
		}

		require.Equal(t, []int{0, 1}, seen)
	})
}

func TestStackGraphReturnsDetachedNodes(t *testing.T) {
	t.Parallel()
	s := makeStackForLoadModeTest(t)
	graph := s.Engine.Graph(t.Context(), engine.SortStrategyAlphabetical)
	a := s.Engine.GetBranch("a")
	graph.RootBranches()[0] = "other"
	graph.Children(a)[0] = "other"
	node := graph.Node(a)
	node.Children[0] = "other"
	node.Parent = "other"
	node.Branch.Parent = "other"
	require.NoError(t, s.Engine.SetScope(t.Context(), a, engine.NewScope("new")))
	require.Equal(t, engine.BranchNames{"main"}, graph.RootBranches())
	require.Equal(t, engine.BranchNames{"b"}, graph.Children(a))
	require.Equal(t, "main", graph.GetNode("a").Parent)
	require.Equal(t, "main", graph.GetNode("a").Branch.Parent)
	require.Empty(t, graph.GetNode("a").Branch.Scope)
	require.Equal(t, "new", a.Scope().String())
}
