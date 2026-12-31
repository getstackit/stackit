package merge

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestExternalRefresh(t *testing.T) {
	e, f := queueFixture(t)
	ctx := t.Context()
	run := func(args ...string) string { return fixtureGit(t, e.git, args...) }
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	old := clearBranch(*e.Result.Consolidation)
	base := run("commit-tree", "main^{tree}", "-p", "main", "-m", "advance")
	run("push", "origin", base+":refs/heads/main")
	before := run("ls-remote", "origin")
	for range 2 {
		require.NoError(t, e.Refresh(ctx, old, false, false))
		require.Equal(t, "reuse", e.Result.Action)
		require.Equal(t, old.SHA, e.Result.Consolidation.SHA)
		require.Equal(t, before, run("ls-remote", "origin"))
	}
	wrong := old
	wrong.SHA = base
	require.Error(t, e.Refresh(ctx, wrong, false, true))
	require.Equal(t, old.SHA, e.Result.Consolidation.SHA)

	// Add the tip's path independently on trunk to create an add/add conflict.
	path := run("diff", "--name-only", "e", "f")
	run("read-tree", base)
	run("update-index", "--add", "--cacheinfo", "100644,"+run("rev-parse", "a:"+run("diff", "--name-only", "main", "a"))+","+path)
	conflict := run("commit-tree", run("write-tree"), "-p", base, "-m", "conflict")
	run("read-tree", "f")
	run("push", "origin", conflict+":refs/heads/main")
	before = run("ls-remote", "origin")
	for _, dry := range []bool{true, false} {
		require.Error(t, e.Refresh(ctx, old, dry, true))
		require.Equal(t, []string{path}, e.Result.Conflicts)
		require.Equal(t, []MemberResult{{PR: 106, Action: "conflict", Message: path}}, e.Result.Results)
		require.Equal(t, before, run("ls-remote", "origin"))
	}
	tip := run("commit-tree", "f^{tree}", "-p", "f", "-p", conflict, "-m", "resolve")
	run("update-ref", "refs/heads/f", tip)
	run("push", "origin", "f")
	f.pulls[106].HeadSHA = tip
	before = run("ls-remote", "origin")
	require.NoError(t, e.Refresh(ctx, old, true, false))
	require.Equal(t, "replace", e.Result.Action)
	require.Equal(t, tip, e.Result.Members[5].SHA)
	require.NotEqual(t, tip, e.Result.PreviousMembers[5].SHA)
	require.Error(t, e.Refresh(ctx, old, false, false))
	require.Equal(t, "withdrawal_required", e.Result.Code)
	require.Equal(t, before, run("ls-remote", "origin"))
	f.failCreate = true
	require.Error(t, e.Refresh(ctx, old, false, true))
	sha := e.Result.Consolidation.SHA
	f.failCreate = false
	f.loseResponse = true
	require.Error(t, e.Refresh(ctx, old, false, true))
	f.loseResponse = false
	require.NoError(t, e.Refresh(ctx, old, false, true))
	require.NoError(t, e.Refresh(ctx, old, false, true))
	require.Equal(t, sha, e.Result.Consolidation.SHA)
	require.Equal(t, run("rev-parse", "f^{tree}"), run("rev-parse", sha+"^{tree}"))
	require.Equal(t, 2, f.creates)
	require.Equal(t, git.PRStateClosed, f.pulls[123].State)
	require.Contains(t, f.pulls[123].Body, "Superseded by #124")
	require.Contains(t, f.pulls[124].Body, "Replaces #123")
	require.NotContains(t, f.pulls[106].Body, old.SHA)
	require.Equal(t, 1, strings.Count(f.pulls[106].Body, sha))
}

// Interleave two reservations so both clients read the same predecessor
// before either publishes. Even disjoint successor names must contend.
func TestExternalRefreshLease(t *testing.T) {
	e, _ := queueFixture(t)
	ctx := t.Context()
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	old := *e.Result.Consolidation
	e.Result.Previous = &old
	writes := make([]func() error, 0, 2)
	for _, name := range []string{"a", "b"} {
		e.Result.Members[5].SHA = fixtureGit(t, e.git, "rev-parse", name)
		s := lockSnapshot{remote: map[string]string{}}
		edits := lockEdits{remote: map[string]*git.Meta{}}
		require.NoError(t, e.reserveReplacement(ctx, s, edits))
		c := old
		c.Branch = e.Result.UtilityBranch()
		writes = append(writes, func() error { return e.applyLocks(ctx, s, edits, &c) })
	}
	require.NoError(t, writes[0]())
	require.Error(t, writes[1]())
	require.Empty(t, fixtureGit(t, e.git, "ls-remote", "origin", headRef(e.Result.UtilityBranch())))
	old.Branch = e.Result.UtilityBranch()
	_, err := e.readCandidate(ctx, old)
	require.ErrorContains(t, err, "utility branch mismatch")
}

func TestExternalRefreshReuseRequiresMemberLocks(t *testing.T) {
	e, _ := queueFixture(t)
	ctx := t.Context()
	run := func(args ...string) string { return fixtureGit(t, e.git, args...) }
	require.NoError(t, e.Prepare(ctx, "f", false, acceptPlan))
	old := clearBranch(*e.Result.Consolidation)
	ref := git.MetadataRefName("f")
	locked := run("rev-parse", ref)
	run("push", "origin", ":"+ref)
	require.NoError(t, e.Inspect(ctx, old))
	require.False(t, e.Result.Results[5].Locked)
	check := func() {
		t.Helper()
		before := run("ls-remote", "origin")
		for _, dry := range []bool{true, false} {
			require.ErrorContains(t, e.Refresh(ctx, old, dry, false), "missing consolidation lock for f")
			require.Equal(t, mismatch, e.Result.Code)
			require.False(t, e.Result.Reused)
		}
		require.Equal(t, before, run("ls-remote", "origin"))
	}
	check()

	// Restore the remote lock and substitute a different member's local metadata.
	run("push", "origin", locked+":"+ref)
	run("update-ref", ref, run("rev-parse", git.MetadataRefName("e")))
	check()
}
