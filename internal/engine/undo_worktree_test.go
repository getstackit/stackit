package engine_test

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type undoWriter struct {
	git.Runner
	beforeWrite func()
}

func (r *undoWriter) UpdateRefs(ctx context.Context, updates []git.RefUpdate, message string) error {
	if r.beforeWrite != nil {
		write := r.beforeWrite
		r.beforeWrite = nil
		write()
	}
	return r.Runner.UpdateRefs(ctx, updates, message)
}

func TestUndoSibling(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"commit", "metadata", "create", "late", "managed", "former", "unchanged"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
			s.WithInitialCommit().CreateBranch("peer").Commit("peer").TrackBranch("peer", "main").Checkout("main")
			path := filepath.Join(t.TempDir(), "peer")
			s.RunGit("worktree", "add", path, "peer")
			if change == "former" {
				s.CreateBranch("former").Commit("former").TrackBranch("former", "peer").Checkout("main")
			}
			if change == "managed" || change == "former" {
				require.NoError(t, s.Engine.RegisterWorktree(ctx, engine.WorktreeRegistration{AnchorBranch: "peer", Path: engine.WorktreePath(path)}))
			}
			require.NoError(t, s.Engine.TakeSnapshot(ctx, snapshotOpts("modify")))
			id := s.Engine.LastSnapshotID()
			mainBefore, err := s.Scene.Repo.GetRevision("main")
			require.NoError(t, err)
			s.Commit("local change").CreateBranch("local").Commit("extra").TrackBranch("local", "main").Checkout("main")
			advance := func() {
				s.RunGit("-C", path, "commit", "--allow-empty", "-m", "peer change")
			}
			switch change {
			case "commit":
				advance()
			case "former":
				s.RunGit("branch", "-D", "former")
				s.RunGit("update-ref", "-d", git.MetadataRefName("former"))
			case "metadata":
				require.NoError(t, s.Engine.SetScope(ctx, s.Engine.GetBranch("peer"), engine.NewScope("changed")))
			case "create", "managed":
				s.RunGit("-C", path, "checkout", "-b", "later")
				advance()
				s.Rebuild().TrackBranch("later", "peer")
				if change == "managed" {
					s.RunGit("-C", path, "checkout", "peer")
				}
			}

			refs := func() string {
				t.Helper()
				out, err := s.Git.Run(ctx, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", git.MetadataRefPrefix)
				require.NoError(t, err)
				return out
			}
			before := refs()
			writer := &undoWriter{Runner: s.Git}
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
			require.NoError(t, err)
			peerTip := func() string {
				t.Helper()
				sha, err := s.Scene.Repo.GetRevision("peer")
				require.NoError(t, err)
				return sha
			}
			want := peerTip()
			if change == "late" {
				writer.beforeWrite = func() {
					advance()
					want = peerTip()
				}
			}
			err = eng.RestoreSnapshot(ctx, id)
			if change != "late" && change != "unchanged" {
				require.ErrorContains(t, err, "another worktree")
				require.ErrorContains(t, err, "undo the local change manually")
				require.Equal(t, before, refs())
				return
			}
			require.NoError(t, err)
			require.Nil(t, writer.beforeWrite)
			require.Equal(t, want, peerTip())
			restored, err := s.Scene.Repo.GetRevision("main")
			require.NoError(t, err)
			require.Equal(t, mainBefore, restored)
		})
	}
}

// A ref changing after inspection must reject the whole restore, including
// deletion of a branch created since the snapshot.
func TestUndoRefConflict(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithInitialCommit()
	require.NoError(t, s.Engine.TakeSnapshot(ctx, snapshotOpts("modify")))
	id := s.Engine.LastSnapshotID()
	s.Commit("new main").CreateBranch("later").Commit("later").TrackBranch("later", "main").Checkout("main")
	writer := &undoWriter{Runner: s.Git}
	eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
	require.NoError(t, err)
	var tip string
	writer.beforeWrite = func() {
		s.Commit("concurrent work")
		var err error
		tip, err = s.Scene.Repo.GetRevision("main")
		require.NoError(t, err)
	}
	require.ErrorContains(t, eng.RestoreSnapshot(ctx, id), "atomic")
	require.NotEmpty(t, tip)
	got, err := s.Scene.Repo.GetRevision("main")
	require.NoError(t, err)
	require.Equal(t, tip, got)
	for _, ref := range []string{"later", git.MetadataRefName("later")} {
		_, err := s.Scene.Repo.GetRevision(ref)
		require.NoError(t, err)
	}
}

func TestUndoCreateInLinkedCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithInitialCommit()
	path := filepath.Join(t.TempDir(), "linked")
	s.RunGit("worktree", "add", "-b", "topic", path, "main")
	r := git.NewRunnerWithPath(path, nil)
	eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: path, Trunk: "main", Git: r})
	require.NoError(t, err)
	require.NoError(t, eng.TakeSnapshot(ctx, snapshotOpts("create")))
	id := eng.LastSnapshotID()
	require.NoError(t, r.CreateAndCheckoutBranch(ctx, "child"))
	require.NoError(t, eng.Rebuild(ctx, "main"))
	require.NoError(t, eng.RestoreSnapshot(ctx, id))
	head, err := r.GetCurrentBranch(ctx)
	require.NoError(t, err)
	require.Equal(t, "topic", head)
	require.False(t, eng.BranchNames().Contains("child"))
}

// An unchanged ancestor is part of the decision to restore a descendant.
// Change only that input immediately before the ref transaction.
func TestUndoOwnershipConflict(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"claim", "replace", "parent"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
			s.WithInitialCommit().CreateBranch("base").Commit("base").TrackBranch("base", "main")
			s.CreateBranch("child").Commit("child").TrackBranch("child", "base")
			register := func(path string) {
				t.Helper()
				require.NoError(t, s.Engine.RegisterWorktree(ctx, engine.WorktreeRegistration{
					AnchorBranch: "base", Path: engine.WorktreePath(path),
				}))
			}
			if change == "replace" {
				register(s.Scene.Dir)
			}
			require.NoError(t, s.Engine.TakeSnapshot(ctx, snapshotOpts("modify")))
			id := s.Engine.LastSnapshotID()
			s.Commit("new tip")
			tip, err := s.Scene.Repo.GetRevision("child")
			require.NoError(t, err)
			writer := &undoWriter{Runner: s.Git}
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
			require.NoError(t, err)
			writer.beforeWrite = func() {
				switch change {
				case "parent":
					s.RunGit("update-ref", "-d", git.MetadataRefName("base"))
				case "claim":
					register(t.TempDir())
				case "replace":
					require.NoError(t, s.Engine.UnregisterWorktree(ctx, "base"))
					register(t.TempDir())
				}
			}
			require.ErrorContains(t, eng.RestoreSnapshot(ctx, id), "atomic")
			require.Nil(t, writer.beforeWrite)
			got, err := s.Scene.Repo.GetRevision("child")
			require.NoError(t, err)
			require.Equal(t, tip, got)
		})
	}
}

func TestUndoGitDirectory(t *testing.T) {
	t.Parallel()
	for _, layout := range []string{"separate", "submodule"} {
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
			root := filepath.Join(s.Scene.Dir, "nested")
			if layout == "submodule" {
				s.RunGit("-c", "protocol.file.allow=always", "submodule", "add", s.Scene.Dir, "nested")
			} else {
				s.RunGit("clone", "--separate-git-dir", filepath.Join(t.TempDir(), "admin"), s.Scene.Dir, root)
			}
			r := git.NewRunnerWithPath(root, nil)
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: root, Trunk: "main", Git: r})
			require.NoError(t, err)
			require.NoError(t, eng.TakeSnapshot(ctx, snapshotOpts("modify")))
			before, err := r.Run(ctx, "rev-parse", "HEAD")
			require.NoError(t, err)
			s.RunGit("-C", root, "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "edit")
			require.NoError(t, eng.RestoreSnapshot(ctx, eng.LastSnapshotID()))
			after, err := r.Run(ctx, "rev-parse", "HEAD")
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestUndoPrefixRenameConcurrentCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
	s.CreateBranch("feat").Commit("original").TrackBranch("feat", "main")
	opts := snapshotOpts("rename")
	opts.Args = []string{"feat/one"}
	require.NoError(t, s.Engine.TakeSnapshot(ctx, opts))
	id := s.Engine.LastSnapshotID()
	s.RunGit("branch", "-m", "feat/one")
	var latest string
	writer := &undoWriter{Runner: s.Git, beforeWrite: func() {
		s.RunGit("commit", "--allow-empty", "-m", "later")
		var err error
		latest, err = s.Scene.Repo.GetRevision("HEAD")
		require.NoError(t, err)
	}}
	eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
	require.NoError(t, err)
	require.ErrorContains(t, eng.RestoreSnapshot(ctx, id), "atomic")
	require.NotEmpty(t, latest)
	name, err := s.Git.GetCurrentBranch(ctx)
	require.NoError(t, err)
	require.Equal(t, "feat/one", name)
	tip, err := s.Scene.Repo.GetRevision(name)
	require.NoError(t, err)
	require.Equal(t, latest, tip)
}

func TestUndoPrefixRenameConcurrentRegistration(t *testing.T) {
	t.Parallel()
	for _, claim := range []string{"feat", "feat/one"} {
		t.Run(claim, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
			s.CreateBranch("feat").Commit("original").TrackBranch("feat", "main")
			opts := snapshotOpts("rename")
			opts.Args = []string{"feat/one"}
			require.NoError(t, s.Engine.TakeSnapshot(ctx, opts))
			id := s.Engine.LastSnapshotID()
			s.RunGit("branch", "-m", "feat/one")
			writer := &undoWriter{Runner: s.Git, beforeWrite: func() {
				require.NoError(t, s.Engine.RegisterWorktree(ctx, engine.WorktreeRegistration{
					AnchorBranch: claim, Path: engine.WorktreePath(t.TempDir()),
				}))
			}}
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
			require.NoError(t, err)
			require.ErrorContains(t, eng.RestoreSnapshot(ctx, id), "atomic")
			require.Nil(t, writer.beforeWrite)
			name, err := s.Git.GetCurrentBranch(ctx)
			require.NoError(t, err)
			require.Equal(t, "feat/one", name)
			require.NoError(t, s.Git.VerifyRef(ctx, git.WorktreeRefName(claim)))
		})
	}
}

// The existing prefix makes an absence check redundant only as long as Git
// still holds that prefix. Replacing it after inspection must reject undo.
func TestUndoMetadataPrefixConflict(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
	s.WithInitialCommit().CreateBranch("feat").Commit("base").TrackBranch("feat", "main")
	s.CreateBranch("child").Commit("child").TrackBranch("child", "feat")
	require.NoError(t, s.Engine.RenameBranch(ctx, s.Engine.GetBranch("feat"), s.Engine.GetBranch("feat/one")))
	require.NoError(t, s.Engine.TakeSnapshot(ctx, snapshotOpts("modify")))
	id := s.Engine.LastSnapshotID()
	s.Commit("new tip")
	before, err := s.Scene.Repo.GetRevision("child")
	require.NoError(t, err)

	writer := &undoWriter{Runner: s.Git}
	eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
	require.NoError(t, err)
	old, err := s.Scene.Repo.GetRevision(git.MetadataRefName("feat"))
	require.NoError(t, err)
	writer.beforeWrite = func() {
		s.RunGit("update-ref", "-d", git.MetadataRefName("feat"))
		s.RunGit("update-ref", git.MetadataRefName("feat/one"), old)
	}
	require.ErrorContains(t, eng.RestoreSnapshot(ctx, id), "atomic")
	require.Nil(t, writer.beforeWrite, "the conflicting writer must have run")
	after, err := s.Scene.Repo.GetRevision("child")
	require.NoError(t, err)
	require.Equal(t, before, after)
	got, err := s.Scene.Repo.GetRevision(git.MetadataRefName("feat/one"))
	require.NoError(t, err)
	require.Equal(t, old, got)
}

func TestUndoPrefixSwap(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"success", "changed-tip", "claimed", "name-reused"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithInitialCommit()
			s.CreateBranch("feat").Commit("original").TrackBranch("feat", "main")
			original, err := s.Scene.Repo.GetRevision("feat")
			require.NoError(t, err)
			require.NoError(t, s.Engine.TakeSnapshot(ctx, snapshotOpts("modify")))
			id := s.Engine.LastSnapshotID()
			s.RunGit("branch", "-m", "feat", "feat/one")
			s.RunGit("update-ref", "-d", git.MetadataRefName("feat"))
			s.Rebuild().TrackBranch("feat/one", "main").Commit("newer").Checkout("main")
			newer, err := s.Scene.Repo.GetRevision("feat/one")
			require.NoError(t, err)
			newerMeta, err := s.Scene.Repo.GetRevision(git.MetadataRefName("feat/one"))
			require.NoError(t, err)
			main, err := s.Scene.Repo.GetRevision("main")
			require.NoError(t, err)

			writer := &undoWriter{Runner: s.Git}
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: writer})
			require.NoError(t, err)
			parked := false
			switch change {
			case "changed-tip":
				writer.beforeWrite = func() { s.RunGit("update-ref", git.BranchRefName("feat/one"), main) }
			case "claimed", "name-reused":
				writer.beforeWrite = func() {
					writer.beforeWrite = func() {
						parked = true
						require.Error(t, s.Git.VerifyRef(ctx, git.BranchRefName("feat/one")))
						if change == "claimed" {
							require.NoError(t, s.Engine.RegisterWorktree(ctx, engine.WorktreeRegistration{
								AnchorBranch: "feat", Path: engine.WorktreePath(t.TempDir()),
							}))
						} else {
							s.RunGit("update-ref", git.BranchRefName("feat"), main)
						}
					}
				}
			}

			err = eng.RestoreSnapshot(ctx, id)
			backup, backupErr := s.Git.ListRefs(ctx, "refs/stackit/undo-backup/")
			require.NoError(t, backupErr)
			switch change {
			case "success":
				require.NoError(t, err)
				tip, err := s.Scene.Repo.GetRevision("feat")
				require.NoError(t, err)
				require.Equal(t, original, tip)
				require.Error(t, s.Git.VerifyRef(ctx, git.BranchRefName("feat/one")))
				require.Empty(t, backup)
			case "changed-tip", "claimed":
				require.ErrorContains(t, err, "atomic")
				require.Error(t, s.Git.VerifyRef(ctx, git.BranchRefName("feat")))
				tip, err := s.Scene.Repo.GetRevision("feat/one")
				require.NoError(t, err)
				want := main
				if change == "claimed" {
					require.True(t, parked)
					require.NoError(t, s.Git.VerifyRef(ctx, git.WorktreeRefName("feat")))
					want = newer
				}
				require.Equal(t, want, tip)
				meta, err := s.Scene.Repo.GetRevision(git.MetadataRefName("feat/one"))
				require.NoError(t, err)
				require.Equal(t, newerMeta, meta)
				require.Empty(t, backup)
			case "name-reused":
				require.ErrorContains(t, err, "git for-each-ref refs/stackit/undo-backup/")
				require.True(t, parked)
				tip, err := s.Scene.Repo.GetRevision("feat")
				require.NoError(t, err)
				require.Equal(t, main, tip)
				require.Error(t, s.Git.VerifyRef(ctx, git.BranchRefName("feat/one")))
				require.Len(t, backup, 2)
				require.Contains(t, slices.Collect(maps.Values(backup)), newer)
				require.Contains(t, slices.Collect(maps.Values(backup)), newerMeta)
			}
		})
	}
}
