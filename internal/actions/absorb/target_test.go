package absorb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

func stageFile(t *testing.T, s *scenario.Scenario, path, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, path), []byte(text), 0600))
	s.RunGit("add", "--", path)
}

func gitOutput(t *testing.T, s *scenario.Scenario, args ...string) string {
	t.Helper()
	out, err := s.Scene.Repo.RunGitCommandAndGetOutput(args...)
	require.NoError(t, err)
	return out
}

func TestAbsorbFromTip(t *testing.T) {
	t.Parallel()
	for _, scoped := range []bool{false, true} {
		name := "nearest change wins"
		if scoped {
			name = "stop at first different scope"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a")
			s.Checkout("a")
			s.CreateBranch("b")
			s.TrackBranch("b", "a")
			stageFile(t, s, "a_test.txt", "second\n")
			s.RunGit("commit", "-m", "second")
			s.CreateBranch("c")
			s.TrackBranch("c", "b")
			stageFile(t, s, "README.md", "see a_test.txt\n")
			s.RunGit("commit", "-m", "docs")
			s.Rebuild()
			if scoped {
				for _, name := range []string{"b", "c"} {
					require.NoError(t, s.Engine.SetScope(t.Context(), s.Engine.GetBranch(name), engine.NewScope("review")))
				}
				s.Rebuild()
			}
			stageFile(t, s, "a_test.txt", "feedback\n")
			require.NoError(t, Action(t.Context(), deps(s), Options{Force: true}, nil))
			require.Equal(t, "c", gitOutput(t, s, "branch", "--show-current"))
			require.Equal(t, "feedback", gitOutput(t, s, "show", "b:a_test.txt"))
			require.Equal(t, "feedback", gitOutput(t, s, "show", "c:a_test.txt"))
			require.NotEqual(t, "feedback", gitOutput(t, s, "show", "a:a_test.txt"))
			require.Empty(t, gitOutput(t, s, "status", "--porcelain"))
		})
	}
}

func TestAbsorbCurrentRestacksPathToTip(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	stageFile(t, s, "a_test.txt", "review fix\n")
	require.NoError(t, Action(t.Context(), deps(s), Options{Force: true, Restack: RestackCurrent}, nil))
	for _, name := range []string{"a", "b", "c"} {
		require.Equal(t, "review fix", gitOutput(t, s, "show", name+":a_test.txt"))
	}
}

func TestAbsorbRedirectedJSON(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	stageFile(t, s, "a_test.txt", "feedback\n")
	path := filepath.Join(s.Scene.Dir, "report[1].json")
	f, err := os.Create(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	other := filepath.Join(s.Scene.Dir, "report1.json")
	require.NoError(t, os.WriteFile(other, []byte("keep"), 0600))

	d := deps(s)
	d.Stdout = f
	d.Out = output.NewConsoleOutput(f, false)
	require.NoError(t, Action(t.Context(), d, Options{JSON: true, Force: true}, nil))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var plan PlanJSON
	require.NoError(t, json.Unmarshal(data, &plan))
	require.Len(t, plan.Absorbed, 1)
	require.Equal(t, []string{"report1.json"}, plan.NewFiles)
	data, err = os.ReadFile(other)
	require.NoError(t, err)
	require.Equal(t, "keep", string(data))
}

func TestAbsorbJSONFromTip(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	for _, step := range []string{"empty", "skipped", "preview", "apply"} {
		opts := Options{JSON: true}
		switch step {
		case "skipped":
			stageFile(t, s, "new.txt", "added")
		case "preview":
			stageFile(t, s, "a_test.txt", "feedback")
		case "apply":
			opts.Force = true
		}
		s.Output.Reset()
		require.NoError(t, Action(t.Context(), deps(s), opts, nil))
		var plan PlanJSON
		require.NoError(t, json.Unmarshal(s.Output.Bytes(), &plan))
		require.Equal(t, "c", plan.CurrentBranch)
		if step != "empty" {
			require.Len(t, plan.Unabsorbable, 1)
		}
		if step == "preview" || step == "apply" {
			require.Len(t, plan.Absorbed, 1)
			require.Equal(t, "a", plan.Absorbed[0].TargetBranch)
		}
	}
	require.Equal(t, "feedback", gitOutput(t, s, "show", "c:a_test.txt"))
}

func TestAbsorbInto(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	stageFile(t, s, "trunk.txt", "old\n")
	s.RunGit("commit", "-m", "baseline")
	s.WithLinearStack("auth", "api", "ui")
	s.Checkout("ui")
	stageFile(t, s, "trunk.txt", "updated\n")
	stageFile(t, s, "auth_test.go", "package auth\n")
	require.NoError(t, Action(t.Context(), deps(s), Options{Into: "auth", Force: true}, nil))
	require.Equal(t, "ui", gitOutput(t, s, "branch", "--show-current"))
	for _, branch := range []string{"auth", "api", "ui"} {
		require.Equal(t, "package auth", gitOutput(t, s, "show", branch+":auth_test.go"))
		require.Equal(t, "updated", gitOutput(t, s, "show", branch+":trunk.txt"))
	}
	require.Empty(t, gitOutput(t, s, "status", "--porcelain"))
}

func TestAbsorbRejectsIneligibleDestinationsBeforeStaging(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithStack(map[string]string{"a": "main", "b": "a", "sibling": "a"})
	s.Checkout("b")
	require.NoError(t, s.Engine.SetScope(t.Context(), s.Engine.GetBranch("b"), engine.NewScope("review")))
	s.Rebuild()
	require.NoError(t, os.WriteFile(filepath.Join(s.Scene.Dir, "b_test.txt"), []byte("wip"), 0600))
	for _, name := range []string{"a", "main", "sibling", "unknown"} {
		require.ErrorContains(t, Action(t.Context(), deps(s), Options{Into: name, Force: true, All: true}, nil), "cannot absorb into")
	}
	require.Empty(t, gitOutput(t, s, "diff", "--cached"))
}
