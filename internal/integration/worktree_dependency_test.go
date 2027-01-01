package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestWorktreeBaseRemoval(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("foundation", "base").Run("create foundation -m foundation")
	sh.WriteFile("server", "api").Run("create server -m server")
	sh.Run("wt create web --from server")
	check := func(command, current string) {
		t.Helper()
		before := sh.Git("show-ref --heads").Output()
		sh.RunExpectError(command).OutputContains("depend on it")
		sh.OnBranch(current)
		require.Equal(t, before, sh.Git("show-ref --heads").Output())
		require.Empty(t, sh.Git("status --porcelain").Output())
	}
	check("pop", "server")
	check("fold", "server")
	check("untrack foundation --force", "server")
	sh.WriteFile("endpoint", "new").Run("create endpoint -m endpoint")
	check("fold --keep", "endpoint")
}

func TestDependentWorktree(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir())
	sh.Run("wt create api")
	api := sh.InWorktree(sh.GetWorktreePath("api"))
	api.WriteFile("api.txt", "original").Run("create server -m server")
	sh.Run("wt create web --from server")
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("ui.txt", "frontend").Run("create ui -m ui")
	old := web.Git("rev-parse HEAD").Output()
	api.WriteFile("api.txt", "amended").Run("modify")
	sh.Run("wt list --needs-attention").OutputContains("from server").OutputContains("rewritten")
	var result struct {
		Stack struct {
			Branches []struct {
				Name         string
				Parent       string
				Children     []string
				NeedsRestack bool `json:"needs_restack"`
			}
		}
	}
	sh.Run("state --json")
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &result))
	require.Len(t, result.Stack.Branches, 3)
	for _, b := range result.Stack.Branches {
		switch b.Name {
		case "server":
			require.Contains(t, b.Children, "ui")
		case "main":
			require.NotContains(t, b.Children, "ui")
		case "ui":
			require.Equal(t, "server", b.Parent)
			require.True(t, b.NeedsRestack)
		}
	}
	require.Equal(t, old, web.Git("rev-parse HEAD").Output())
	api.RunExpectError("delete server --force").OutputContains("depend on it")
	web.WriteUnstaged("pending.txt", "local change")
	sh.Run("restack --all-stacks")
	require.Equal(t, old, web.Git("rev-parse HEAD").Output())
	require.NoError(t, os.Remove(filepath.Join(web.Dir(), "pending.txt")))
	web.Run("restack")
	check := func(parent, content string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(web.Dir(), "api.txt"))
		require.NoError(t, err)
		require.Equal(t, content, string(data))
		require.Equal(t, "1", strings.TrimSpace(web.Git("rev-list --count "+parent+"..HEAD").Output()))
		require.Equal(t, web.Git("rev-parse "+parent).Output(), web.Git("rev-parse HEAD^").Output())
		web.OnBranch("ui")
	}
	check("server", "amended")
	api.Run("rename backend")
	api.WriteFile("api.txt", "advanced").Git("commit -m advanced")
	sh.Run("wt list --tree").OutputContains("from backend").OutputContains("advanced by 1 commit")
	web.Run("restack")
	check("backend", "advanced")
	sh.Run("wt run --name tests --from ui -- /bin/sh -c 'test -f ui.txt'")
	sh.Run("wt create docs --from backend")
	sh.Run("wt list --tree").OutputContains("from ui")
	sh.Run("wt list --json").OutputContains(`"worktree": "web"`).OutputContains(`"status": "current"`)
	SimulateMerge(sh, "backend")
	sh.Run("wt list --needs-attention").OutputContains("landed")
	web.Run("restack")
	check("main", "advanced")
	sh.RunExpectError("wt create broken --from missing")
}

func TestDependentWorktreeHoldsActiveSession(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create api")
	api := sh.InWorktree(sh.GetWorktreePath("api"))
	api.WriteFile("api.txt", "original").Run("create server -m server")
	cmd, writer, path := startWorktreeSession(t, sh, "--from", "server")
	web := sh.InWorktree(path)
	web.WriteFile("ui.txt", "frontend").Run("create ui -m ui")
	old := web.Git("rev-parse HEAD").Output()
	api.WriteFile("api.txt", "amended").Run("modify")
	sh.Run("restack --all-stacks")
	require.Equal(t, old, web.Git("rev-parse HEAD").Output())
	require.NoError(t, writer.Close())
	require.NoError(t, cmd.Wait())
	web.Run("restack")
	require.Equal(t, web.Git("rev-parse server").Output(), web.Git("rev-parse HEAD^").Output())
}

func TestDetachDependentWorktree(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("api", "base").Run("create server -m server")
	sh.Run("wt create web --from server")
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("ui", "frontend").Run("create ui -m ui")
	tip := web.Git("rev-parse HEAD").Output()

	sh.Git("branch -m server backend")
	sh.RunExpectError("wt detach web").OutputContains("server")
	require.DirExists(t, web.Dir())
	sh.Git("branch -m backend server")
	sh.WriteFile("api", "updated").Run("modify")
	sh.Run("wt detach web")
	sh.ExpectBranchParent("ui", "server")
	require.Equal(t, tip, sh.Git("rev-parse ui").Output())
	sh.Run("restack --branch ui")
	require.Equal(t, sh.Git("rev-parse server").Output(), sh.Git("rev-parse ui^").Output())
}

func TestMissingWorktreeBaseHoldsOnlyDependentStack(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("api", "base").Run("create server -m server")
	sh.Run("wt create web --from server")
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("ui", "frontend").Run("create ui -m ui")
	web.WriteFile("tests", "tests").Run("create tests -m tests")
	before := web.Git("rev-parse ui tests").Output()
	sh.Checkout("main").Git("branch -D server")
	sh.WriteFile("other", "independent").Run("create other -m other")
	sh.Checkout("main").WriteFile("trunk", "advanced").Git("commit -m advance")

	sh.Run("sync --restack --all-stacks --dry-run").OutputContains("git branch -- 'server'")
	sh.Run("sync --restack --all-stacks --dry-run --json")
	var preview struct {
		Restack []string `json:"would_restack"`
		Held    []string `json:"skipped_stacks"`
	}
	require.NoError(t, json.Unmarshal([]byte(sh.Output()), &preview))
	require.Equal(t, []string{"other"}, preview.Restack)
	require.Len(t, preview.Held, 1)
	sh.Run("restack --all-stacks --json").OutputContains("missing worktree base server")
	require.Equal(t, before, web.Git("rev-parse ui tests").Output())
	require.Equal(t, sh.Git("rev-parse main").Output(), sh.Git("rev-parse other^").Output())
	web.Run("restack --only --json").OutputContains("missing worktree base server")
	sh.Git("branch -- server " + preview.Held[0])
	web.Run("restack --json").OutputNotContains("missing worktree base")
}

func TestWorktreeDependencyChain(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"web", "docs"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.SetWorktreeBasePath(t.TempDir())
			sh.WriteFile("api", "api").Run("create api -m api")
			sh.Run("wt create web --from api")
			web := sh.InWorktree(sh.GetWorktreePath("web"))
			web.WriteFile("ui", "ui").Run("create ui -m ui")
			sh.Run("wt create docs --from ui")
			docs := sh.InWorktree(sh.GetWorktreePath("docs"))
			docs.WriteFile("guide", "guide").Run("create guide -m guide")
			before := sh.Git("rev-parse api ui guide").Output()
			sh.Run("rename server")
			sh.Run("wt list --tree").OutputContains("from server").OutputContains("from ui")
			if order == "web" {
				sh.Run("wt detach web")
				sh.ExpectBranchParent("ui", "server")
				sh.Run("wt list --tree").OutputContains("from ui")
				docs.OnBranch("guide")
				sh.Run("wt detach docs")
			} else {
				sh.Run("wt detach docs")
				sh.ExpectBranchParent("guide", "ui")
				web.OnBranch("ui")
				sh.Run("wt detach web")
			}
			sh.ExpectBranchParent("ui", "server")
			sh.ExpectBranchParent("guide", "ui")
			require.Equal(t, before, sh.Git("rev-parse server ui guide").Output())
		})
	}
}

func TestRestackWorktreeDependenciesInOnePass(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"restack --all-stacks --json", "restack --all-stacks --parallel --json", "sync --restack --all-stacks"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t, WithRemote())
			sh.SetWorktreeBasePath(t.TempDir())
			sh.WriteFile("api", "base").Run("create zapi -m api").Run("wt create web --from zapi")
			web := sh.InWorktree(sh.GetWorktreePath("web"))
			web.WriteFile("ui", "frontend").Run("create ui -m ui")
			sh.Run("wt create tests --from ui")
			tests := sh.InWorktree(sh.GetWorktreePath("tests"))
			tests.WriteFile("test", "tests").Run("create e2e -m tests")
			sh.Checkout("main").WriteFile("trunk", "advance").Git("commit -m advance").Git("push origin main")
			sh.Run("sync --restack --all-stacks --dry-run --json")
			var preview struct {
				Restack []string `json:"would_restack"`
			}
			require.NoError(t, json.Unmarshal([]byte(sh.Output()), &preview))
			seen := []string{}
			for _, name := range preview.Restack {
				if name == "zapi" || name == "ui" || name == "e2e" {
					seen = append(seen, name)
				}
			}
			require.Equal(t, []string{"zapi", "ui", "e2e"}, seen)
			sh.Run(command)
			require.Equal(t, sh.revParse("main"), sh.revParse("zapi^"))
			require.Equal(t, sh.revParse("zapi"), sh.revParse("ui^"))
			require.Equal(t, sh.revParse("ui"), sh.revParse("e2e^"))
			require.Empty(t, web.gitStatus())
			require.Empty(t, tests.gitStatus())
		})
	}
}

func TestRestackPreservesLocalCommitOnDependentAnchor(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"restack", "sync --restack"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t, WithRemote())
			sh.SetWorktreeBasePath(t.TempDir())
			sh.WriteFile("api", "original source\n").Run("create api -m api")
			sh.Run("wt create web --from api")
			anchor := findWorktreeAnchor(t, sh)
			web := sh.InWorktree(sh.GetWorktreePath("web"))
			web.WriteFile("local", "anchor work\n").Git("commit -m 'Commit directly on the anchor'")
			localRev := sh.revParse(anchor)
			web.WriteFile("ui", "frontend\n").Run("create ui -m ui")
			require.Equal(t, localRev, recordedParentRev(t, sh, "ui"))

			web.Run(command)
			require.Equal(t, sh.revParse("api"), sh.revParse(anchor))
			sh.CommitCount("api", "ui", 2)
			require.Equal(t, "local\nui", strings.TrimSpace(sh.Git("diff --name-only api..ui").Output()))

			sh.WriteFile("api", "rewritten source\n").Run("modify")
			web.Run(command)
			sh.CommitCount("api", "ui", 2)
			require.Equal(t, "local\nui", strings.TrimSpace(sh.Git("diff --name-only api..ui").Output()))
			tip := sh.revParse("ui")
			web.Run(command)
			require.Equal(t, tip, sh.revParse("ui"))
		})
	}
}

func TestRestackPreservesLocalCommitAfterDependentAnchorSwitchesToTrunk(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("api", "source work\n").Run("create api -m api")
	sh.Run("wt create web --from api")
	anchor := findWorktreeAnchor(t, sh)
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("local", "anchor work\n").Git("commit -m 'Commit directly on the anchor'")
	web.WriteFile("ui", "frontend\n").Run("create ui -m ui")

	sh.Checkout("main").Git("merge --squash api").Git("commit -m 'Squash API'").
		WriteFile("api", "later trunk edit\n").Git("commit -m 'Edit API on trunk'").
		Git("push origin main").SetPrState("api", "MERGED")
	web.Run("restack --branch " + anchor + " --only")
	require.Equal(t, sh.revParse("main"), sh.revParse(anchor))
	web.Run("restack --only")
	sh.CommitCount("main", "ui", 2)
	require.Equal(t, "local\nui", strings.TrimSpace(sh.Git("diff --name-only main..ui").Output()))
}

func TestRestackWorktreeAfterAnchorSwitchesToTrunk(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t, WithRemote())
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("api", "source work\n").Run("create api -m api")
	sh.Run("wt create web --from api")
	anchor := findWorktreeAnchor(t, sh)
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	web.WriteFile("ui", "frontend\n").Run("create ui -m ui")

	sh.Checkout("main").Git("merge --squash api").Git("commit -m 'Squash API'").
		WriteFile("api", "later trunk edit\n").Git("add api").Git("commit -m 'Edit API on trunk'").
		Git("push origin main").SetPrState("api", "MERGED")
	// Advance only the marker first, leaving ui on the pre-squash source.
	web.Run("restack --branch " + anchor + " --only")
	require.Equal(t, sh.revParse("main"), sh.revParse(anchor))
	web.Run("restack --only").OutputNotContains("conflict")
	sh.CommitCount("main", "ui", 1)

	// A later Git commit on the same anchor still belongs to the new child.
	web.Git("checkout "+anchor).Commit("local", "Commit directly on the anchor")
	web.WriteFile("new-ui", "more frontend\n").Run("create new-ui -m 'New UI'")
	AdvanceMain(sh, "unrelated")
	web.Run("restack").OutputNotContains("incomplete")
	sh.CommitCount("main", "new-ui", 2)
	require.Equal(t, sh.revParse("main"), sh.revParse(anchor))
}

func TestRepairAfterLegacyDetachUndo(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	sh.WriteFile("api", "base").Run("create api -m api")
	sh.Run("wt create web --from api")
	web := sh.InWorktree(sh.GetWorktreePath("web"))
	anchor := strings.TrimSpace(web.Git("branch --show-current").Output())
	require.NotEmpty(t, anchor)
	web.WriteFile("ui", "frontend").Run("create ui -m ui")
	tip := web.revParse("HEAD")

	// Reproduce the state left by v0.32.0: the anchor and child are
	// present but the checkout and its registration are gone.
	sh.Git("worktree remove " + web.Dir()).Git("update-ref -d refs/stackit/worktrees/" + anchor)
	sh.Checkout("ui").RunExpectError("modify -m updated").OutputContains("stackit worktree repair " + anchor)
	sh.Checkout("main").Run("wt repair")
	sh.RunExpectError("wt repair " + anchor).OutputContains("git worktree add")
	sh.Git("worktree add " + web.Dir() + " " + anchor)
	sh.Run("wt repair " + anchor).OutputContains("registered checkout")
	sh.Run("wt detach " + anchor)
	sh.ExpectBranchParent("ui", "api")
	require.Equal(t, tip, sh.revParse("ui"))
}

func TestCyclicWorktreeDependenciesHoldOnlyAffectedStacks(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"restack --all-stacks --json", "restack --all-stacks --parallel --json", "sync --restack --all-stacks"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			sh := NewTestShellInProcess(t, WithRemote())
			sh.SetWorktreeBasePath(t.TempDir()).Run("wt create alpha")
			alpha := sh.InWorktree(sh.GetWorktreePath("alpha"))
			anchor := strings.TrimSpace(alpha.Git("branch --show-current").Output())
			alpha.WriteFile("first", "alpha").Run("create a -m alpha")
			sh.Run("wt create beta --from a")
			beta := sh.InWorktree(sh.GetWorktreePath("beta"))
			beta.WriteFile("second", "beta").Run("create b -m beta")
			sh.Run("wt create gamma --from b")
			gamma := sh.InWorktree(sh.GetWorktreePath("gamma"))
			gamma.WriteFile("third", "gamma").Run("create c -m gamma")

			// Create a cycle in stored metadata. Creating worktrees normally
			// validates the source, so only the existing edge is rewritten.
			ref := git.MetadataRefName(anchor)
			var meta git.Meta
			require.NoError(t, json.Unmarshal([]byte(sh.Git("cat-file blob "+ref).Output()), &meta))
			contents, err := json.Marshal(meta.WithWorktreeBase("b"))
			require.NoError(t, err)
			runner := git.NewRunnerWithPath(sh.Dir(), nil)
			sha, err := git.One(runner.CreateBlobs(ctx, string(contents)))
			require.NoError(t, err)
			sh.Git("update-ref " + ref + " " + sha)

			before := sh.Git("rev-parse a b c").Output()
			sh.WriteFile("other", "unrelated").Run("create other -m other")
			sh.Checkout("main").WriteFile("trunk", "advance").Git("commit -m advance").Git("push origin main")
			sh.Run("sync --restack --all-stacks --dry-run --json")
			var preview struct {
				Restack []string `json:"would_restack"`
				Held    []string `json:"skipped_stacks"`
			}
			require.NoError(t, json.Unmarshal([]byte(sh.Output()), &preview))
			require.Equal(t, []string{"other"}, preview.Restack)
			require.Len(t, preview.Held, 3)

			sh.Run(command).OutputContains("worktree dependency cycle").OutputContains("stackit worktree list --tree")
			sh.Run("restack --branch c --only --json").OutputContains("worktree dependency cycle")
			require.Equal(t, before, sh.Git("rev-parse a b c").Output())
			require.Equal(t, sh.revParse("main"), sh.revParse("other^"))
			require.Empty(t, alpha.gitStatus())
			require.Empty(t, beta.gitStatus())
			require.Empty(t, gamma.gitStatus())
		})
	}
}
