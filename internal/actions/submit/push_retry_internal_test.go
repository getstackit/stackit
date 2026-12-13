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
	failPush map[string]error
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
		results[spec.BranchName] = e.failPush[spec.BranchName]
	}
	return results
}

// When GitHub rebases a native Stack after its bottom PR merges, it races the
// push merge drain makes for the same branches. A lease lost to a rewrite with
// identical content is retried against that exact tip; a lease lost to a real
// content change, or any other push failure, is left as the error it was.
//
// A successful retry replaces the remote's commit metadata, so it is reported
// as a branch warning through the handler: in --json mode it must land in the
// JSON document, never as a stray line on stdout.
func TestRetryRewrittenToSameContent(t *testing.T) {
	t.Parallel()

	eng := &retryEngine{
		sameTree: map[string]string{"rebased-by-github": "abc1234567", "retry-fails": "def1234567"},
		failPush: map[string]error{"retry-fails": git.ErrStaleRemoteInfo},
	}
	results := git.PushResults{
		"pushed":            nil,
		"rebased-by-github": git.ErrStaleRemoteInfo,
		"retry-fails":       git.ErrStaleRemoteInfo,
		"someone-else":      git.ErrStaleRemoteInfo,
	}
	handler := newSubmission(nil)

	retryRewrittenToSameContent(t.Context(), Deps{Engine: eng, Out: output.NewNullOutput()}, "origin", results, git.PushOptions{}, handler)

	require.ElementsMatch(t, []git.PushSpec{
		{BranchName: "rebased-by-github", LeaseMode: git.PushLeaseExplicit, ExpectedRemoteSHA: "abc1234567"},
		{BranchName: "retry-fails", LeaseMode: git.PushLeaseExplicit, ExpectedRemoteSHA: "def1234567"},
	}, eng.pushed)
	require.NoError(t, results["rebased-by-github"])
	require.ErrorIs(t, results["retry-fails"], git.ErrStaleRemoteInfo)
	require.ErrorIs(t, results["someone-else"], git.ErrStaleRemoteInfo, "a real content change must still be refused")
	require.NoError(t, results["pushed"])

	require.Len(t, handler.result.Branches, 1, "only a successful retry is reported")
	branch := handler.result.Branches[0]
	require.Equal(t, "rebased-by-github", branch.Branch)
	require.Len(t, branch.Warnings, 1)
	require.Contains(t, branch.Warnings[0], "rewritten with identical content")
}
