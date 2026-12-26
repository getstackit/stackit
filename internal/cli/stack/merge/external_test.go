package merge

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	action "github.com/getstackit/stackit/internal/actions/merge"
	"github.com/getstackit/stackit/internal/app"
)

func TestExternalJSONFlags(t *testing.T) {
	test := func(t *testing.T, code string, args ...string) {
		t.Helper()
		cmd := NewMergeCmd(func(*app.Context, action.PostMergeAction) error { t.Fatal("unexpected merge callback"); return nil })
		var out, diag bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&diag)
		cmd.SetArgs(append(args, "--json"))
		require.Error(t, cmd.Execute())
		require.Equal(t, 1, strings.Count(out.String(), "\n"))
		var result action.ExternalResult
		require.NoError(t, json.Unmarshal(out.Bytes(), &result))
		require.Equal(t, 1, result.Version)
		require.Equal(t, "error", result.State)
		require.Equal(t, code, result.Code)
	}
	for _, flag := range []string{"--wait", "--wait=false", "--force=false", "--method=merge", "--scope=x", "--stacks=a,b", "--skip-local-ci"} {
		t.Run(flag, func(t *testing.T) { test(t, "invalid_selection", "ship", "--prepare-only", "--branch=f", flag) })
	}
	test(t, "confirmation_required", "ship", "--prepare-only")
	test(t, "invalid_selection", "ship")
	for _, name := range []string{"abort", "finalize", "refresh"} {
		test(t, "confirmation_required", name, "--pr", "123", "--head", strings.Repeat("a", 40))
		test(t, "invalid_selection", name, "--pr", "123", "--head", "short", "--yes")
	}
}
