package merge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/mergestatus"
	"github.com/getstackit/stackit/internal/output"
)

func TestMergeStatusJSONScope(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	snapshot := engine.NewStackSnapshot("main", "main", []engine.BranchSnapshot{
		{Name: "main"}, {Name: "a", Parent: "main", ExplicitScope: engine.NewScope("feature")}, {Name: "b", Parent: "main"},
	}, engine.SortStrategyAlphabetical)
	err := printMergeStatusJSON(out, mergestatus.Build(snapshot, nil, nil, true))
	require.NoError(t, err)
	var result struct {
		Stacks []struct{ Scope json.RawMessage }
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	require.Len(t, result.Stacks, 2)
	require.JSONEq(t, `"feature"`, string(result.Stacks[0].Scope))
	require.Nil(t, result.Stacks[1].Scope)
}
