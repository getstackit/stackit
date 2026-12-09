package submit

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// retryEngine answers only the two calls the lease retry makes.
type retryEngine struct {
	Engine
	sameTree map[string]string
	pushed   []git.PushSpec
}

func (e *retryEngine) RemoteTipsWithSameTree(_ context.Context, _ string, branchNames []string) map[string]string {
	found := map[string]string{}
	for _, name := range branchNames {
		if sha, ok := e.sameTree[name]; ok {
			found[name] = sha
		}
	}
	return found
}

func (e *retryEngine) PushBranches(_ context.Context, _ string, specs []git.PushSpec, _ git.PushOptions) git.PushResults {
	e.pushed = append(e.pushed, specs...)
	results := git.PushResults{}
	for _, spec := range specs {
		results[spec.BranchName] = nil
	}
	return results
}

// When GitHub rebases a native Stack after its bottom PR merges, it races the
// push merge drain makes for the same branches. A lease lost to a rewrite with
// identical content is retried against that exact tip; a lease lost to a real
// content change, or any other push failure, is left as the error it was.
func TestRetryRewrittenToSameContent(t *testing.T) {
	t.Parallel()

	eng := &retryEngine{sameTree: map[string]string{"rebased-by-github": "abc123"}}
	results := git.PushResults{
		"pushed":            nil,
		"rebased-by-github": git.ErrStaleRemoteInfo,
		"someone-else":      git.ErrStaleRemoteInfo,
	}

	retryRewrittenToSameContent(t.Context(), Deps{Engine: eng, Out: output.NewNullOutput()}, "origin", results, git.PushOptions{})

	require.Equal(t, []git.PushSpec{{BranchName: "rebased-by-github", LeaseMode: git.PushLeaseExplicit, ExpectedRemoteSHA: "abc123"}}, eng.pushed)
	require.NoError(t, results["rebased-by-github"])
	require.ErrorIs(t, results["someone-else"], git.ErrStaleRemoteInfo, "a real content change must still be refused")
	require.NoError(t, results["pushed"])
}
