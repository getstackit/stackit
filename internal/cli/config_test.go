package cli_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func TestConfigCommand(t *testing.T) {
	t.Parallel()

	t.Run("config get returns default pattern when not set", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Get branch.pattern (should return default)
		output, err := s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.NoError(t, err, "config get command failed: %s", output)

		// Should return default pattern
		require.Equal(t, "{username}/{date}/{message}", strings.TrimSpace(output))
	})

	t.Run("config set and get branch.pattern", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Set a custom pattern
		pattern := "{username}/{date}/{message}"
		output, err := s.RunCliAndGetOutput("config", "set", "branch.pattern", pattern)
		require.NoError(t, err, "config set command failed: %s", output)
		require.Contains(t, output, "Set branch.pattern to:")

		// Get the pattern back
		output, err = s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, pattern, strings.TrimSpace(output))
	})

	t.Run("config set and get stack.shape", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		output, err := s.RunCliAndGetOutput("config", "set", "stack.shape", "linear")
		require.NoError(t, err, "config set command failed: %s", output)
		require.Contains(t, output, "Set stack.shape to: linear")

		output, err = s.RunCliAndGetOutput("config", "get", "stack.shape")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "linear", strings.TrimSpace(output))
	})

	t.Run("config set rejects pattern without message placeholder", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Try to set a pattern without {message}
		output, err := s.RunCliAndGetOutput("config", "set", "branch.pattern", "{username}/{date}")
		require.Error(t, err, "config set should fail without {message} placeholder")
		require.Contains(t, output, "must contain {message}")

		// Verify pattern was not set (should still be default)
		output, err = s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.NoError(t, err)
		require.Equal(t, "{username}/{date}/{message}", strings.TrimSpace(output))
	})

	t.Run("config set accepts pattern with only message placeholder", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Set pattern with only {message}
		pattern := "{message}"
		output, err := s.RunCliAndGetOutput("config", "set", "branch.pattern", pattern)
		require.NoError(t, err, "config set command failed: %s", output)

		// Verify it was set
		output, err = s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.NoError(t, err)
		require.Equal(t, pattern, strings.TrimSpace(output))
	})

	t.Run("config get fails for unknown key", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Try to get unknown key
		output, err := s.RunCliAndGetOutput("config", "get", "unknown-key")
		require.Error(t, err, "config get should fail for unknown key")
		require.Contains(t, output, "unknown configuration key")
	})

	t.Run("config set fails for unknown key", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Try to set unknown key
		output, err := s.RunCliAndGetOutput("config", "set", "unknown-key", "value")
		require.Error(t, err, "config set should fail for unknown key")
		require.Contains(t, output, "unknown configuration key")
	})

	t.Run("config get fails when not in git repository", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		s := scenario.NewScenarioParallel(t, nil).WithInProcess(true)
		s.Scene.Dir = tmpDir // Use empty dir instead of the one with git repo

		// Don't initialize git or stackit - just try to run config get
		output, err := s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.Error(t, err, "config get should fail when not in git repository")
		require.Contains(t, output, "not a git repository")
	})

	t.Run("config set fails when not in git repository", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		s := scenario.NewScenarioParallel(t, nil).WithInProcess(true)
		s.Scene.Dir = tmpDir // Use empty dir instead of the one with git repo

		// Don't initialize git or stackit - just try to run config set
		output, err := s.RunCliAndGetOutput("config", "set", "branch.pattern", "{message}")
		require.Error(t, err, "config set should fail when not in git repository")
		require.Contains(t, output, "not a git repository")
	})

	t.Run("config set persists pattern across commands", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Set a custom pattern
		pattern := "{username}/dev/{date}/{message}"
		s.RunCli("config", "set", "branch.pattern", pattern)

		// Get it back
		output, err := s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.NoError(t, err)
		require.Equal(t, pattern, strings.TrimSpace(output))

		// Set a different pattern
		pattern2 := "{date}/{message}"
		s.RunCli("config", "set", "branch.pattern", pattern2)

		// Verify it changed
		output, err = s.RunCliAndGetOutput("config", "get", "branch.pattern")
		require.NoError(t, err)
		require.Equal(t, pattern2, strings.TrimSpace(output))
	})

	t.Run("config get submit.footer returns true by default", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Get submit.footer (should return true by default)
		output, err := s.RunCliAndGetOutput("config", "get", "submit.footer")
		require.NoError(t, err, "config get command failed: %s", output)

		// Should return true
		require.Equal(t, "true", strings.TrimSpace(output))
	})

	t.Run("config set and get submit.footer", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		// Set submit.footer to false
		output, err := s.RunCliAndGetOutput("config", "set", "submit.footer", "false")
		require.NoError(t, err, "config set command failed: %s", output)
		require.Contains(t, output, "Set submit.footer to:")

		// Get submit.footer back
		output, err = s.RunCliAndGetOutput("config", "get", "submit.footer")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "false", strings.TrimSpace(output))

		// Set submit.footer to true
		output, err = s.RunCliAndGetOutput("config", "set", "submit.footer", "true")
		require.NoError(t, err, "config set command failed: %s", output)

		// Get submit.footer back
		output, err = s.RunCliAndGetOutput("config", "get", "submit.footer")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "true", strings.TrimSpace(output))
	})

	t.Run("config set, get, and unset github.stack", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		output, err := s.RunCliAndGetOutput("config", "get", "github.stack")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "false", strings.TrimSpace(output))

		output, err = s.RunCliAndGetOutput("config", "set", "github.stack", "true")
		require.NoError(t, err, "config set command failed: %s", output)
		require.Contains(t, output, "Set github.stack to: true")

		output, err = s.RunCliAndGetOutput("config", "get", "github.stack")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "true", strings.TrimSpace(output))

		output, err = s.RunCliAndGetOutput("config", "unset", "github.stack")
		require.NoError(t, err, "config unset command failed: %s", output)
		require.Contains(t, output, "Unset github.stack")

		output, err = s.RunCliAndGetOutput("config", "get", "github.stack")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "false", strings.TrimSpace(output))
	})

	t.Run("config set get and unset undo.enabled", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		output, err := s.RunCliAndGetOutput("config", "get", "undo.enabled")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "true", strings.TrimSpace(output))

		output, err = s.RunCliAndGetOutput("config", "set", "undo.enabled", "false")
		require.NoError(t, err, "config set command failed: %s", output)
		require.Contains(t, output, "Set undo.enabled to: false")

		output, err = s.RunCliAndGetOutput("config", "get", "undo.enabled")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "false", strings.TrimSpace(output))

		output, err = s.RunCliAndGetOutput("config", "unset", "undo.enabled")
		require.NoError(t, err, "config unset command failed: %s", output)
		require.Contains(t, output, "Unset undo.enabled")

		output, err = s.RunCliAndGetOutput("config", "get", "undo.enabled")
		require.NoError(t, err, "config get command failed: %s", output)
		require.Equal(t, "true", strings.TrimSpace(output))
	})

	t.Run("config list includes undo.enabled", func(t *testing.T) {
		t.Parallel()
		s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)

		output, err := s.RunCliAndGetOutput("config", "list")
		require.NoError(t, err, "config list command failed: %s", output)
		require.Contains(t, output, "undo.enabled")
		require.Contains(t, output, "true")
	})
}

func TestConfigPersonalOptions(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)
	store := git.NewConfigStore(s.Scene.Dir)
	for _, opt := range config.Options {
		key := opt.CLIKey()
		if key == "" {
			continue
		}
		setKey, value := key, "example"
		switch opt.Type {
		case config.StringList:
			setKey += ".add"
		case config.Bool:
			value = strconv.FormatBool(opt.Default == false)
		case config.Int:
			value = strconv.Itoa(opt.Min + 2)
		case config.String:
			if len(opt.ValidValues) != 0 {
				value = opt.ValidValues[0]
			} else if key == config.YAMLPathBranchPattern {
				value = "test/{message}"
			}
		}

		s.RunCli("config", "set", setKey, value)
		stored, err := store.Get(opt.GitKey)
		require.NoError(t, err)
		require.Equal(t, value, stored, key)
		out, err := s.RunCliAndGetOutput("config", "get", key)
		require.NoError(t, err, key)
		require.Equal(t, value, strings.TrimSpace(out), key)
		if opt.ClearOnly || opt.Add != nil {
			s.RunCli("config", "set", key+".clear", "true")
		} else {
			s.RunCli("config", "unset", key)
		}
		require.False(t, store.Exists(opt.GitKey), key)
	}
}

func TestConfigResetUndo(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)
	s.RunCli("config", "set", "undo.enabled", "false")
	s.RunCli("config", "reset")
	out, err := s.RunCliAndGetOutput("config", "get", "undo.enabled")
	require.NoError(t, err)
	require.Equal(t, "true", strings.TrimSpace(out))
}

func TestConfigRejectsSpecialKeys(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)
	for _, args := range [][]string{
		{"set", "hooks.post-worktree-create", "example"},
		{"set", "hooks.approved.pre-modify", "example"},
		{"get", "hooks.approved"},
		{"unset", "hooks.post-worktree-create"},
		{"set", "submit.labels", "example"},
		{"set", "submit.labels.remove", "example"},
		{"set", "undo.enabled.clear", "true"},
		{"unset", "trunks"},
	} {
		out, err := s.RunCliAndGetOutput(append([]string{"config"}, args...)...)
		require.Error(t, err, args)
		require.Contains(t, out, "unknown configuration key")
	}
}

func TestConfigOverviews(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInProcess(true)
	team := []byte(`undo:
  enabled: false
maxConcurrency: 0
submit:
  labels: [shared]
  reviewers: [alice]
trunks: [develop]
`)
	require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, config.ProjectConfigFileName), team, 0600))
	s.RunCli("config", "set", "submit.labels.add", "local")
	s.RunCli("config", "set", "undo.enabled", "true")

	list, err := s.RunCliAndGetOutput("config", "--list")
	require.NoError(t, err)
	show, err := s.RunCliAndGetOutput("config", "show")
	require.NoError(t, err)
	for _, opt := range config.Options {
		if key := opt.CLIKey(); key != "" {
			require.Contains(t, list, key+":")
			require.Contains(t, show, "  "+key+" ")
		}
	}
	require.Contains(t, list, "trunks: develop")
	require.Contains(t, list, "submit.labels: local, shared")
	require.Contains(t, list, "ci.command: (not set)")
	require.NotContains(t, list, "hooks.")
	require.NotContains(t, show, "hooks.post-worktree-create")
	compact := strings.Join(strings.Fields(show), " ")
	require.Contains(t, compact, "maxConcurrency = 0 (team)")
	require.Contains(t, compact, "undo.enabled = true (personal)")
	require.Contains(t, compact, "submit.labels = local, shared (personal)")
	require.Contains(t, compact, "submit.reviewers = alice (team)")
	require.Contains(t, compact, "ci.command = (not set) (default)")
	require.Contains(t, compact, "hooks.approved = (not set) (default)")

	s.RunCli("config", "reset")
	show, err = s.RunCliAndGetOutput("config", "show")
	require.NoError(t, err)
	compact = strings.Join(strings.Fields(show), " ")
	require.Contains(t, compact, "undo.enabled = false (team)")
	require.Contains(t, compact, "submit.labels = shared (team)")
}
