package integrations

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"
)

func TestStackOrderWorktreeAnchor(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("workflow needs %s", tool)
		}
	}
	data, err := githubTemplates.ReadFile("github/templates/stackit.yml")
	require.NoError(t, err)
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct{ Name, Run string }
		}
	}
	require.NoError(t, yaml.Unmarshal(data, &workflow))
	var script string
	for _, step := range workflow.Jobs["check-stack-order"].Steps {
		if step.Name == "Verify Stack Order" {
			script = step.Run
		}
	}
	require.NotEmpty(t, script)
	const bottom = `{"parentBranchName":"wt","prInfo":{"base":"main","trunkAnchor":"wt"}}`
	for _, tc := range []struct {
		name, eventBase, metadata string
		pass                      bool
	}{
		{"anchor", "main", bottom, true},
		{"different event base", "api", bottom, false},
		{"dependent", "main", `{"parentBranchName":"wt","prInfo":{"base":"api","trunkAnchor":"wt"}}`, false},
		{"stale anchor", "main", `{"parentBranchName":"other","prInfo":{"base":"main","trunkAnchor":"wt"}}`, false},
		{"ordinary parent", "main", `{"parentBranchName":"api","prInfo":{"base":"main"}}`, false},
		{"ordinary root", "main", `{"parentBranchName":"main"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Run the installed script with a fixed remote and no retry delays.
			cmd := exec.CommandContext(t.Context(), "bash", "-eo", "pipefail", "-c", `
				git() { if [ "$1" = show ]; then echo "$METADATA"; fi; }
				sleep() { :; }
			`+script)
			cmd.Env = append(cmd.Environ(), "BRANCH_NAME=child", "BASE_BRANCH="+tc.eventBase, "METADATA="+tc.metadata)
			output, err := cmd.CombinedOutput()
			if tc.pass {
				require.NoError(t, err, string(output))
			} else {
				require.Error(t, err)
				require.Contains(t, string(output), "not at the bottom")
			}
		})
	}
}
