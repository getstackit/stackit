package absorb

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type previewReads struct {
	engine.Engine
	subjects []string
}

func (r *previewReads) BatchCommits(ctx context.Context, branches engine.Branches) map[string]git.Commits {
	r.subjects = append(r.subjects, branches.Names()...)
	return r.Engine.BatchCommits(ctx, branches)
}

func TestAbsorbPreviewOwners(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("first", "second", "third")
	s.Checkout("third")
	stageFile(t, s, "second_test.txt", "updated\n")
	d := deps(s)
	reads := &previewReads{Engine: s.Engine}
	d.Engine = reads
	require.NoError(t, Action(t.Context(), d, Options{DryRun: true}, nil))
	require.Equal(t, []string{"second"}, reads.subjects)

	// Both branches own the same commit. The earlier branch in repository
	// order wins for display, even when it is outside the downstack path.
	s.RunGit("branch", "alias", "second")
	s.Rebuild()
	s.TrackBranch("alias", "first")
	s.Output.Reset()
	reads.subjects = nil
	require.NoError(t, Action(t.Context(), d, Options{DryRun: true}, nil))
	require.Equal(t, []string{"alias"}, reads.subjects)
	require.Contains(t, s.Output.String(), "alias")
	s.Output.Reset()
	require.NoError(t, Action(t.Context(), d, Options{JSON: true}, nil))
	var plan PlanJSON
	require.NoError(t, json.Unmarshal(s.Output.Bytes(), &plan))
	require.Len(t, plan.Absorbed, 1)
	require.Equal(t, "alias", plan.Absorbed[0].TargetBranch)
	require.Equal(t, []string{"alias"}, reads.subjects, "JSON needs no commit subjects")
}

func TestPreviewCommitOwnersReusesHistory(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack("a", "b", "c")
	known := s.Engine.ReadBranchCommitNodes(t.Context(), s.Engine.AllBranches())
	sha := gitOutput(t, s, "rev-parse", "b")
	selected := engine.CommitBranchMap{sha: "b"}
	trace := filepath.Join(t.TempDir(), "reads")
	ctx := git.WithCommandEnv(t.Context(), "GIT_TRACE2_EVENT="+trace)
	require.Equal(t, selected, s.Engine.PreviewCommitOwners(ctx, selected, known))
	known.Set("a", []git.CommitNode{{SHA: sha}})
	require.Equal(t, "a", s.Engine.PreviewCommitOwners(ctx, selected, known)[sha])
	require.Equal(t, "b", selected[sha], "preview must not change rewrite destinations")
	require.NoFileExists(t, trace)
}

func TestMissingPreviewOwner(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	hunk := git.Hunk{File: "file", NewStart: 1, NewCount: 1}
	printAbsorbPreview(t.Context(), "Would absorb:", map[string][]git.Hunk{"abc": {hunk}}, nil, nil, s.Engine, deps(s).Out)
	require.Contains(t, s.Output.String(), unknown)
	data, err := GeneratePlanJSON(t.Context(), "main", []git.HunkTarget{{CommitSHA: "abc", Hunk: hunk}}, nil, nil, nil, s.Engine)
	require.NoError(t, err)
	require.Contains(t, string(data), `"target_branch": "unknown"`)
}

func TestPrintAbsorbPreviewMultipleCommitsSameBranch(t *testing.T) {
	t.Parallel()

	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).
		WithStack(map[string]string{
			"branch-a": "main",
		})

	s.Checkout("branch-a")
	s.Scene.Repo.CreateChangeAndCommit("first commit", "file-a")
	s.Scene.Repo.CreateChangeAndCommit("second commit", "file-b")

	commits, err := s.Engine.GetBranch("branch-a").CommitIDs(t.Context())
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(commits), 2)
	// GetAllCommits returns newest-first; "first commit" was made before
	// "second commit".
	secondSHA, firstSHA := commits[0], commits[1]

	hunksByCommit := map[string][]git.Hunk{
		firstSHA: {
			{File: "file-a", NewStart: 1, NewCount: 1, Content: "+a"},
		},
		secondSHA: {
			{File: "file-b", NewStart: 1, NewCount: 1, Content: "+b"},
		},
	}

	out := output.NewTestOutput()
	owners := map[string]string{firstSHA: "branch-a", secondSHA: "branch-a"}
	printAbsorbPreview(t.Context(), "Will absorb:", hunksByCommit, nil, owners, s.Engine, out)

	printed := out.String()
	require.Contains(t, printed, "first commit")
	require.Contains(t, printed, "second commit")
}
