package integration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEditPreviews(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.WriteFile("a", "one").Run("create a -m a")
	sh.WriteFile("b", "two").Run("create b -m b")
	refs := sh.Git("show-ref").Output()
	for _, cmd := range []string{"move --onto main", "fold", "squash", "reorder --order b,a"} {
		sh.Run(cmd + " --dry-run --json")
		require.True(t, json.Valid([]byte(sh.Output())), sh.Output())
		sh.OutputContains(`"status":"clean"`)
		require.Equal(t, refs, sh.Git("show-ref").Output())
		sh.OnBranch("b")
	}
	sh.RunExpectError("reorder --order b,b --dry-run")
	sh.Git("checkout a").WriteFile("b", "other version").Git("commit -m divergent").Git("checkout b")
	sh.Run("fold --dry-run --json").OutputContains(`"status":"conflict"`).OutputContains(`"files":["b"]`)
	sh.OnBranch("b")
}
