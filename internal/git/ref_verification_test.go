package git

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreparedPrefixVerification(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "init", "-q", dir).Run())
	r, ok := NewRunnerWithPath(dir, nil).(*runner)
	require.True(t, ok)
	ctx := t.Context()
	sha, err := One(r.CreateBlobs(ctx, "registration"))
	require.NoError(t, err)
	ref := WorktreeRefName("feat")
	claim := func() error {
		_, err := r.Run(ctx, "update-ref", ref, sha)
		return err
	}
	err = r.withAbsentRefs(ctx, []string{ref}, func() error {
		require.ErrorContains(t, claim(), "cannot lock ref")
		return r.UpdateRefs(ctx, []RefUpdate{{RefName: ref + "/one", VerifyOnly: true}}, "")
	})
	require.NoError(t, err)
	require.NoError(t, claim(), "the prefix lock must be released after publication")
}
