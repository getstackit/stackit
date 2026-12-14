package engine

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

// Generation identifies the branch list and metadata version within one
// engine. It does not version HEAD or the contents of Git refs.
func (s *StackSnapshot) Generation() uint64 { return s.generation }

func TestStackSnapshot(t *testing.T) {
	t.Parallel()
	input := []BranchSnapshot{
		{Name: "tip", Parent: "a"},
		{Name: "z", Parent: "main"},
		{Name: "main"},
		{Name: "a", Parent: "main", ExplicitScope: NewScope("scope"), pr: &PrInfo{Number: new(git.PRNumber(42))}},
		{Name: "clear", Parent: "tip", ExplicitScope: NewScope("none")},
		{Name: "orphan", Parent: "missing"},
	}
	s := NewStackSnapshot("main", "tip", input, SortStrategySmart)
	input[0].Parent = "z"
	s.BranchNames()[0] = "changed"
	s.Children("main")[0] = "changed"
	s.RootBranches()[0] = "changed"
	b, ok := s.Branch("a")
	require.True(t, ok)
	*b.PRInfo().Number = 0
	require.Equal(t, git.PRNumber(42), *b.PRInfo().Number)
	require.Equal(t, "tip", s.BranchNames()[0])
	require.Equal(t, BranchNames{"main", "orphan"}, s.RootBranches())
	require.Equal(t, BranchNames{"a", "z"}, s.Children("main"))
	require.Equal(t, BranchNames{"a", "tip", "clear"}, s.Subtree("a"))
	tip, ok := s.Branch("tip")
	require.True(t, ok)
	require.Equal(t, 2, tip.Depth)
	require.Equal(t, "a", tip.Parent)
	require.Equal(t, NewScope("scope"), tip.Scope)
	clearBranch, _ := s.Branch("clear")
	require.Empty(t, clearBranch.Scope)
	require.Equal(t, "missing", s.PRBase("orphan"))
	require.Equal(t, "a", s.StackRoot("clear"))
	require.Equal(t, "a", s.StackRoot("a"))
	for _, name := range []string{"main", "missing", "orphan"} {
		require.Empty(t, s.StackRoot(name))
	}
}

func TestStackSnapshotCycles(t *testing.T) {
	t.Parallel()
	s := NewStackSnapshot("main", "c", []BranchSnapshot{
		{Name: "child", Parent: "b"},
		{Name: "a", Parent: "b"},
		{Name: "b", Parent: "c"},
		{Name: "c", Parent: "a"},
		{Name: "self", Parent: "self"},
		{Name: "main"},
		{Name: "valid", Parent: "main"},
	}, SortStrategySmart)
	require.Equal(t, BranchNames{"b", "child"}, s.Subtree("b"))
	require.Empty(t, s.StackRoot("child"))
	require.Equal(t, "b", s.ComponentRoot("child"))
	require.Equal(t, "missing", s.ComponentRoot("missing"))
	require.Equal(t, "valid", s.StackRoot("valid"))
	for _, name := range []string{"a", "b", "c", "self"} {
		b, ok := s.Branch(name)
		require.True(t, ok)
		require.Empty(t, b.Parent)
		require.Zero(t, b.Depth)
	}
}

func TestStackSnapshotDeepChain(t *testing.T) {
	t.Parallel()
	const depth = 10000
	input := make([]BranchSnapshot, 0, depth+1)
	for i := depth; i >= 0; i-- {
		input = append(input, BranchSnapshot{Name: strconv.Itoa(i), Parent: strconv.Itoa(i - 1)})
	}
	s := NewStackSnapshot("0", strconv.Itoa(depth), input, SortStrategyAlphabetical)
	tip, _ := s.Branch(s.CurrentBranch())
	require.Equal(t, depth, tip.Depth)
	require.Equal(t, "1", s.StackRoot(tip.Name))
	require.Len(t, s.Subtree("0"), depth+1)
}

func TestSnapshotStackSelectionAndDisplay(t *testing.T) {
	t.Parallel()
	s := NewStackSnapshot("main", "tip", []BranchSnapshot{
		{Name: "main"},
		{Name: "other", Parent: "main"},
		{Name: "anchor", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor, ExplicitScope: NewScope("project")},
		{Name: "a", Parent: "anchor", pr: &PrInfo{Number: new(git.PRNumber(1))}},
		{Name: "tip", Parent: "a"},
		{Name: "empty", Parent: "main", BranchType: git.BranchTypeWorktreeAnchor},
	}, SortStrategyAlphabetical)
	selected, err := s.SelectStacks(BranchNames{"other", "anchor"})
	require.NoError(t, err)
	require.Equal(t, BranchNames{"other", "anchor", "a", "tip"}, selected.AllBranchNames())
	require.False(t, selected[0].IsCurrent())
	stack := selected[1]
	require.True(t, stack.IsCurrent())
	require.True(t, stack.HasWorktree())
	require.Equal(t, NewScope("project"), stack.Scope())
	require.Equal(t, 1, stack.PRCount())
	require.Equal(t, 2, stack.DisplayCount())
	stack.Branches()[0] = "changed"
	require.Equal(t, "anchor", stack.Root().Name)
	display := slices.Collect(stack.DisplayBranches())
	require.Len(t, display, 2)
	require.Equal(t, "a", display[0].Name)
	require.Empty(t, display[0].Parent)
	require.Equal(t, 1, display[0].Depth)
	require.Equal(t, "a", display[1].Parent)
	require.Equal(t, 2, display[1].Depth)
	original, _ := s.Branch("a")
	require.Equal(t, "anchor", original.Parent)
	require.Equal(t, 2, original.Depth)

	empty, ok := s.Stack("empty")
	require.True(t, ok)
	require.Empty(t, slices.Collect(empty.DisplayBranches()))
	require.Zero(t, empty.DisplayCount())
	for _, name := range []string{"main", "tip", "unknown", ""} {
		got, err := s.SelectStacks(BranchNames{"other", name})
		require.ErrorContains(t, err, "stack root "+name+" not found")
		require.Nil(t, got)
	}
}

func TestPRInfoDetachedFromMetadata(t *testing.T) {
	t.Parallel()
	original := &PrInfo{Number: new(git.PRNumber(42)), Title: "Original", BaseSHA: "local", LockReason: LockReasonUser, MergeBranch: "merge"}
	meta := mergePrInfoIntoMeta(git.NewMeta(), original)
	*original.Number = 0
	read := NewPrInfoFromMeta(meta)
	require.Equal(t, git.PRNumber(42), *read.Number)
	*read.Number = 1
	read.Title = "Modified"
	current := NewPrInfoFromMeta(meta)
	require.Equal(t, "local", current.BaseSHA)
	data, err := json.Marshal(current)
	require.NoError(t, err)
	require.JSONEq(t, `{"number":42,"title":"Original","lock_reason":"user","merge_branch":"merge","is_draft":false}`, string(data))
}
