package merge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/stackview"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/shippable"
)

func TestMergeStatusJSONScope(t *testing.T) {
	t.Parallel()
	out := output.NewTestOutput()
	err := PrintMergeStatusJSON(out, &shippable.AnalysisResult{Stacks: []shippable.Stack{
		{Stack: stackview.StackInfo{RootBranch: "a", Scope: engine.NewScope("feature")}},
		{Stack: stackview.StackInfo{RootBranch: "b"}},
	}})
	require.NoError(t, err)
	var result struct {
		Stacks []struct{ Scope json.RawMessage }
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	require.Len(t, result.Stacks, 2)
	require.JSONEq(t, `"feature"`, string(result.Stacks[0].Scope))
	require.Nil(t, result.Stacks[1].Scope)
}
