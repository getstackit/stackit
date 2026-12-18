package absorb

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type reviewHandler struct {
	review func([]Proposal, []Destination) ([]string, error)
}

func (h reviewHandler) Confirm(string, bool) (bool, error) { return true, nil }

func (h reviewHandler) Review(items []Proposal, tips []Destination) ([]string, error) {
	return h.review(items, tips)
}

func TestReviewFromTip(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	stageFile(t, s, "a_test.txt", "feedback")
	stageFile(t, s, "b_test.txt", "leave staged")
	stageFile(t, s, "new_test.go", "package auth\n")
	handler := &reviewHandler{review: func(items []Proposal, tips []Destination) ([]string, error) {
		require.Len(t, items, 3)
		require.Equal(t, "a", items[0].Branch)
		require.Equal(t, "b", items[1].Branch)
		require.Empty(t, items[2].SHA)
		require.Equal(t, "a", tips[2].Branch)
		return []string{items[0].SHA, "", tips[2].SHA}, nil
	}}
	require.NoError(t, Action(t.Context(), deps(s), Options{}, handler))
	require.Equal(t, "feedback", gitOutput(t, s, "show", "a:a_test.txt"))
	require.Equal(t, "package auth", gitOutput(t, s, "show", "a:new_test.go"))
	require.Equal(t, "package auth", gitOutput(t, s, "show", "c:new_test.go"))
	require.Equal(t, "b_test.txt", gitOutput(t, s, "diff", "--cached", "--name-only"))
	require.Equal(t, "c", gitOutput(t, s, "branch", "--show-current"))
}

func TestReviewCancel(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	stageFile(t, s, "a_test.txt", "feedback")
	before := gitOutput(t, s, "write-tree")
	head := gitOutput(t, s, "rev-parse", "HEAD")
	canceled := errors.New("cancel")
	handler := &reviewHandler{review: func([]Proposal, []Destination) ([]string, error) { return nil, canceled }}
	require.ErrorIs(t, Action(t.Context(), deps(s), Options{Review: true}, handler), canceled)
	require.Equal(t, before, gitOutput(t, s, "write-tree"))
	require.Equal(t, head, gitOutput(t, s, "rev-parse", "HEAD"))
	require.Empty(t, gitOutput(t, s, "stash", "list"))
}

func TestReviewFailureKeepsEveryBranchAndEdit(t *testing.T) {
	t.Parallel()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
	s.Checkout("c")
	stageFile(t, s, "a_test.txt", "first fix")
	stageFile(t, s, "c_test.txt", "last fix")
	before := gitOutput(t, s, "write-tree")
	refs := gitOutput(t, s, "show-ref", "--heads")
	handler := &reviewHandler{review: func(items []Proposal, tips []Destination) ([]string, error) {
		// The first patch applies. The second file does not yet exist on b.
		require.Equal(t, "b", tips[1].Branch)
		return []string{items[0].SHA, tips[1].SHA}, nil
	}}
	require.ErrorContains(t, Action(t.Context(), deps(s), Options{Review: true}, handler), "failed to apply hunks")
	require.Equal(t, refs, gitOutput(t, s, "show-ref", "--heads"))
	require.Equal(t, "c", gitOutput(t, s, "branch", "--show-current"))
	require.Equal(t, before, gitOutput(t, s, "write-tree"))
	require.Empty(t, gitOutput(t, s, "diff"))
	require.Empty(t, gitOutput(t, s, "stash", "list"))
}

func TestAbsorbRespectsOtherWorktree(t *testing.T) {
	t.Parallel()
	for _, dirty := range []bool{true, false} {
		name := "refresh clean checkout"
		if dirty {
			name = "protect dirty checkout"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
			s.Checkout("c")
			other := filepath.Join(t.TempDir(), "lower")
			s.RunGit("worktree", "add", other, "a")
			path := filepath.Join(other, "a_test.txt")
			if dirty {
				require.NoError(t, os.WriteFile(path, []byte("other edits"), 0600))
			}
			stageFile(t, s, "a_test.txt", "feedback\n")
			err := Action(t.Context(), deps(s), Options{Force: true}, nil)
			if dirty {
				require.ErrorContains(t, err, "uncommitted changes")
				require.Equal(t, "a_test.txt", gitOutput(t, s, "diff", "--cached", "--name-only"))
			} else {
				require.NoError(t, err)
				require.Empty(t, gitOutput(t, s, "-C", other, "status", "--short"))
			}
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			if dirty {
				require.Equal(t, "other edits", string(content))
			} else {
				require.Equal(t, "feedback\n", string(content))
			}
			require.Equal(t, "c", gitOutput(t, s, "branch", "--show-current"))
		})
	}
}
