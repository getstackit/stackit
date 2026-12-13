package engine_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestDiscoverIndependentStacks(t *testing.T) {
	t.Parallel()

	t.Run("returns stacks rooted at direct trunk children", func(t *testing.T) {
		t.Parallel()

		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"stack-a":       "main",
				"stack-a-child": "stack-a",
				"stack-a-leaf":  "stack-a-child",
				"stack-b":       "main",
				"stack-b-child": "stack-b",
			})

		stacks := s.Engine.StackSnapshot(t.Context(), engine.SortStrategyAlphabetical).IndependentStacks()

		require.Len(t, stacks, 2)
		require.Equal(t, "stack-a", stacks[0].Root().Name)
		require.Equal(t, engine.BranchNames{"stack-a", "stack-a-child", "stack-a-leaf"}, stacks[0].Branches())
		require.Equal(t, "stack-b", stacks[1].Root().Name)
		require.Equal(t, engine.BranchNames{"stack-b", "stack-b-child"}, stacks[1].Branches())
	})

	t.Run("returns no stacks when trunk has no tracked children", func(t *testing.T) {
		t.Parallel()

		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)

		stacks := s.Engine.StackSnapshot(t.Context(), engine.SortStrategyAlphabetical).IndependentStacks()

		require.Empty(t, stacks)
	})

	t.Run("includes branching descendants under the same root", func(t *testing.T) {
		t.Parallel()

		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
			WithStack(map[string]string{
				"root":    "main",
				"child-a": "root",
				"child-b": "root",
			})

		stacks := s.Engine.StackSnapshot(t.Context(), engine.SortStrategyAlphabetical).IndependentStacks()

		require.Len(t, stacks, 1)
		require.Equal(t, "root", stacks[0].Root().Name)
		require.Equal(t, engine.BranchNames{"root", "child-a", "child-b"}, stacks[0].Branches())
	})
}
