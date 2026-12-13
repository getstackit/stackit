package engine

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// graphFixture keeps graph benchmarks independent of repository I/O.
type graphFixture struct {
	StackView
	branches []BranchSnapshot
	current  string
}

func (f *graphFixture) GetBranch(name string) Branch { return NewBranch(name, nil) }
func (f *graphFixture) StackSnapshot(_ context.Context, strategy SortStrategy) *StackSnapshot {
	return NewStackSnapshot("main", f.current, f.branches, strategy)
}

func newGraphFixture(depth int, siblings bool) *graphFixture {
	f := &graphFixture{branches: []BranchSnapshot{{Name: "main"}}}
	parent := "main"
	for i := range depth {
		name := fmt.Sprintf("branch-%04d", i)
		f.branches = append(f.branches, BranchSnapshot{Name: name, Parent: parent})
		if siblings {
			sibling := fmt.Sprintf("sibling-%04d", i)
			f.branches = append(f.branches, BranchSnapshot{Name: sibling, Parent: parent})
		}
		parent = name
	}
	f.current = parent
	return f
}

func TestStackGraphSmartSortActivePath(t *testing.T) {
	t.Parallel()
	for _, current := range []string{"branch-0002", "", "missing"} {
		t.Run(current, func(t *testing.T) {
			t.Parallel()
			f := newGraphFixture(3, true)
			f.current = current
			g := BuildStackGraph(t.Context(), f, SortStrategySmart, nil)
			parent := "main"
			for i := range 3 {
				branch := fmt.Sprintf("branch-%04d", i)
				sibling := fmt.Sprintf("sibling-%04d", i)
				want := BranchNames{sibling, branch}
				if current == "branch-0002" {
					want = BranchNames{branch, sibling}
				}
				require.Equal(t, want, g.GetNode(parent).Children)
				parent = branch
			}
		})
	}
}

func TestStackGraphDeepGroups(t *testing.T) {
	t.Parallel()
	f := newGraphFixture(100, true)
	g := BuildStackGraph(t.Context(), f, SortStrategyAlphabetical, nil)
	groups := g.DepthGroups()
	require.Len(t, groups, 101)
	require.Equal(t, []string{"main"}, groups[0].Branches.Names())
	for depth := 1; depth <= 100; depth++ {
		require.Equal(t, depth, groups[depth].Depth)
		require.Equal(t, []string{
			fmt.Sprintf("branch-%04d", depth-1),
			fmt.Sprintf("sibling-%04d", depth-1),
		}, groups[depth].Branches.Names())
	}
}

func BenchmarkStackGraphSmartSort(b *testing.B) {
	for _, depth := range []int{100, 1000} {
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			f := newGraphFixture(depth, true)
			b.ReportAllocs()
			for b.Loop() {
				BuildStackGraph(b.Context(), f, SortStrategySmart, nil)
			}
		})
	}
}

func BenchmarkStackGraphDepthGroups(b *testing.B) {
	for _, depth := range []int{100, 1000} {
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			f := newGraphFixture(depth, false)
			g := BuildStackGraph(b.Context(), f, SortStrategyAlphabetical, nil)
			b.ReportAllocs()
			for b.Loop() {
				g.DepthGroups()
			}
		})
	}
}

func TestStackGraphCyclicMetadata(t *testing.T) {
	t.Parallel()
	f := &graphFixture{current: "tip", branches: []BranchSnapshot{
		{Name: "main"}, {Name: "a", Parent: "b"}, {Name: "b", Parent: "a"},
		{Name: "tip", Parent: "b"}, {Name: "good", Parent: "main"},
	}}
	g := BuildStackGraph(t.Context(), f, SortStrategySmart, nil)
	require.Equal(t, BranchNames{"a", "b", "main"}, g.RootBranches())
	require.Equal(t, []string{"b", "tip"}, g.FullStack(f.GetBranch("tip")).Names())
	require.Equal(t, []string{"main", "good"}, g.CollectBranches(f.GetBranch("main")).Names())
	require.False(t, g.IsRelated(f.GetBranch("a"), f.GetBranch("b")))
	require.Len(t, g.DepthGroups(), 2)
}
