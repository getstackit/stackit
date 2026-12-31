package integration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/impact"
)

func TestModifyImpact(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("types", "base").Run("create api -m api")
	sh.Run("wt create web --from api")
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("types", "frontend").Run("create ui -m ui")
	web.WriteFile("test", "tests").Run("create tests -m tests")
	sh.Run("impact api --json").OutputContains("web")
	sh.WriteUnstaged("types", "new api")
	before := sh.Git("show-ref").Output()
	sh.Run("modify -a --dry-run --json")
	var report impact.Report
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &report), sh.Output())
	require.Len(t, report.Branches, 3)
	require.Equal(t, 1, report.Conflicts)
	require.Equal(t, []string{"types"}, report.Branches[1].Files)
	require.Equal(t, "blocked", report.Branches[2].Status)
	require.Equal(t, before, sh.Git("show-ref").Output())
	require.Empty(t, sh.Git("diff --cached --name-only").Output())
	sh.Run("modify --dry-run --json").OutputContains(`"conflicts":0`)
	sh.RunExpectError("modify --json")
}
