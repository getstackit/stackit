package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/cli"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/session"
	"github.com/getstackit/stackit/testhelpers"
)

// normalizeDir resolves symlinks in the directory path.
// This is needed on macOS where /var is a symlink to /private/var.
func normalizeDir(t *testing.T, dir string) string {
	t.Helper()
	normalized, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return normalized
}

// writeProjectConfig writes a .stackit.yaml file to the repo root
func writeProjectConfig(t *testing.T, dir string, content string) {
	t.Helper()
	normalizedDir := normalizeDir(t, dir)
	path := filepath.Join(normalizedDir, ".stackit.yaml")
	err := os.WriteFile(path, []byte(content), 0644)
	require.NoError(t, err)
}

// addApprovedHook adds a hook to the approved hooks list in git config
func addApprovedHook(t *testing.T, dir string, hook string) {
	t.Helper()
	cmd := exec.Command("git", "config", "--local", "--add", "stackit.hooks.approvedPostWorktreeCreate", hook)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "failed to add approved hook: %s", string(out))
}

func TestWorktreePostCreateHooks(t *testing.T) {
	t.Parallel()
	t.Run("filters empty hooks from config", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// Create .stackit.yaml with empty hooks mixed in
		writeProjectConfig(t, sh.Dir(), `hooks:
  post-worktree-create:
    - ""
    - touch .valid_hook_ran
    - "   "
`)
		sh.Git("add .stackit.yaml").Git("commit -m 'add hooks config'")

		// Pre-approve only the valid hook (using git config)
		addApprovedHook(t, sh.Dir(), "touch .valid_hook_ran")

		// Create a worktree
		sh.WriteFile("empty.txt", "empty").
			Run("create emptystack -w -m 'empty hook test'")

		// Get the worktree path
		worktreePath := sh.GetWorktreePath("emptystack")

		// Verify only the valid hook ran (empty hooks were filtered)
		markerPath := filepath.Join(worktreePath, ".valid_hook_ran")
		_, err := os.Stat(markerPath)
		require.NoError(t, err, "Valid hook should have run and created marker file at %s", markerPath)
	})

	t.Run("runs approved hooks after worktree creation", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// Create .stackit.yaml with a hook that creates a marker file
		// This needs to be committed to main FIRST so it's available in the main repo
		// when the hooks run (worktrees are created from trunk)
		writeProjectConfig(t, sh.Dir(), `hooks:
  post-worktree-create:
    - touch .hook_ran
`)
		// Commit to main so it persists across branch checkouts
		sh.Git("add .stackit.yaml").Git("commit -m 'add hooks config'")

		// Pre-approve the hook (using git config)
		addApprovedHook(t, sh.Dir(), "touch .hook_ran")

		// Create a worktree
		sh.WriteFile("feature.txt", "feature content").
			Run("create myfeature -w -m 'feature branch'")

		// Get the worktree path
		worktreePath := sh.GetWorktreePath("myfeature")

		// Verify the hook created the marker file in the worktree
		markerPath := filepath.Join(worktreePath, ".hook_ran")
		_, err := os.Stat(markerPath)
		require.NoError(t, err, "Hook should have created marker file at %s", markerPath)
	})

	t.Run("runs multiple hooks in order", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// Create .stackit.yaml with multiple hooks
		// Commit to main first so it's available when hooks run
		writeProjectConfig(t, sh.Dir(), `hooks:
  post-worktree-create:
    - echo "first" > .hook_order
    - echo "second" >> .hook_order
`)
		sh.Git("add .stackit.yaml").Git("commit -m 'add hooks config'")

		// Pre-approve both hooks (using git config)
		addApprovedHook(t, sh.Dir(), `echo "first" > .hook_order`)
		addApprovedHook(t, sh.Dir(), `echo "second" >> .hook_order`)

		// Create a worktree
		sh.WriteFile("multi.txt", "multi").
			Run("create multistack -w -m 'multi hook test'")

		// Get the worktree path
		worktreePath := sh.GetWorktreePath("multistack")

		// Verify hooks ran in order
		orderPath := filepath.Join(worktreePath, ".hook_order")
		content, err := os.ReadFile(orderPath)
		require.NoError(t, err, "Failed to read hook order file")
		expected := "first\nsecond\n"
		require.Equal(t, expected, string(content), "Hooks should run in order")
	})

	t.Run("skips unapproved hooks", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// Create .stackit.yaml with a hook
		// Commit to main first
		writeProjectConfig(t, sh.Dir(), `hooks:
  post-worktree-create:
    - touch .unapproved_hook_ran
`)
		sh.Git("add .stackit.yaml").Git("commit -m 'add hooks config'")

		// Do NOT pre-approve the hook - trunk is already set by init

		// Create a worktree (hook should be skipped since it requires approval and we're non-interactive)
		sh.WriteFile("skip.txt", "skip").
			Run("create skipstack -w -m 'skip hook test'")

		// Get the worktree path
		worktreePath := sh.GetWorktreePath("skipstack")

		// Verify the hook did NOT create the marker file (since it's unapproved and prompts fail in non-interactive mode)
		markerPath := filepath.Join(worktreePath, ".unapproved_hook_ran")
		_, err := os.Stat(markerPath)
		require.ErrorIs(t, err, os.ErrNotExist, "Unapproved hook should not have run - marker file should not exist at %s", markerPath)
	})

	t.Run("no hooks configured does nothing", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// No .stackit.yaml file - should work fine without hooks

		// Create a worktree
		sh.WriteFile("nohooks.txt", "nohooks").
			Run("create nohookstack -w -m 'no hooks test'")

		// Just verify worktree was created successfully
		worktreePath := sh.GetWorktreePath("nohookstack")
		_, err := os.Stat(worktreePath)
		require.NoError(t, err, "Worktree should exist at %s", worktreePath)
	})

	t.Run("hooks run for worktree create command", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// Create .stackit.yaml with a hook
		// Commit to main first
		writeProjectConfig(t, sh.Dir(), `hooks:
  post-worktree-create:
    - touch .wt_create_hook_ran
`)
		sh.Git("add .stackit.yaml").Git("commit -m 'add hooks config'")

		// Pre-approve the hook (using git config)
		addApprovedHook(t, sh.Dir(), "touch .wt_create_hook_ran")

		// Create a worktree using the worktree create command
		sh.Run("worktree create my-worktree")

		// Get the worktree path using worktree open
		sh.Run("worktree open my-worktree")
		worktreePath := strings.TrimSpace(sh.Output())

		// Verify the hook created the marker file
		markerPath := filepath.Join(worktreePath, ".wt_create_hook_ran")
		_, err := os.Stat(markerPath)
		require.NoError(t, err, "Hook should have created marker file at %s", markerPath)
	})

	t.Run("hook failure does not prevent worktree creation", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)

		// Create .stackit.yaml with a failing hook followed by a successful one
		writeProjectConfig(t, sh.Dir(), `hooks:
  post-worktree-create:
    - exit 1
    - touch .after_failure_hook_ran
`)
		sh.Git("add .stackit.yaml").Git("commit -m 'add hooks config'")

		// Pre-approve both hooks (using git config)
		addApprovedHook(t, sh.Dir(), "exit 1")
		addApprovedHook(t, sh.Dir(), "touch .after_failure_hook_ran")

		// Create a worktree - should succeed despite hook failure
		sh.WriteFile("fail.txt", "fail").
			Run("create failstack -w -m 'fail hook test'")

		// Get the worktree path
		worktreePath := sh.GetWorktreePath("failstack")

		// Verify worktree was created
		_, err := os.Stat(worktreePath)
		require.NoError(t, err, "Worktree should exist despite hook failure")

		// Verify the second hook still ran (hooks continue after failure)
		markerPath := filepath.Join(worktreePath, ".after_failure_hook_ran")
		_, err = os.Stat(markerPath)
		require.NoError(t, err, "Second hook should have run after first hook failed")
	})
}

func TestWorktreeTransferHooksCanCreateBranches(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir())
	binary := testhelpers.GetSharedBinaryPath()
	require.NoError(t, testhelpers.GetBinaryError())
	var cfg strings.Builder
	cfg.WriteString("hooks:\n")
	for _, hook := range []struct{ phase, branch string }{
		{"pre-worktree-attach", "before-attach"},
		{"post-worktree-create", "inside-attach"},
		{"post-worktree-attach", "after-attach"},
		{"pre-worktree-detach", "before-detach"},
		{"post-worktree-detach", "after-detach"},
	} {
		command := fmt.Sprintf("%q --no-interactive create %s", filepath.ToSlash(binary), hook.branch)
		_, _ = fmt.Fprintf(&cfg, "  %s:\n    - %q\n", hook.phase, command)
		cmd := exec.CommandContext(t.Context(), "git", "config", "--local", "--add", "stackit.hooks.approved."+hook.phase, command)
		cmd.Dir = sh.Dir()
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	writeProjectConfig(t, sh.Dir(), cfg.String())
	sh.Git("add .stackit.yaml").Git("commit -m 'add worktree hooks'")
	sh.WriteFile("work", "draft").Run("create topic -m topic")
	sh.Run("wt attach topic")
	sh.ExpectBranchParent("before-attach", "topic")
	sh.ExpectBranchParent("inside-attach", "topic")
	sh.ExpectBranchParent("after-attach", "main")
	peer := sh.InWorktree(sh.GetWorktreePath("topic"))
	peer.OnBranch("inside-attach")

	sh.Run("wt detach topic")
	sh.ExpectBranchParent("topic", "main")
	sh.ExpectBranchParent("before-detach", "after-attach")
	sh.ExpectBranchParent("after-detach", "before-detach")
}

type runningStackit struct {
	process *os.Process
	done    chan struct{}
	err     error
}

func startStackit(t *testing.T, cwd string, args ...string) *runningStackit {
	t.Helper()
	binary := testhelpers.GetSharedBinaryPath()
	require.NoError(t, testhelpers.GetBinaryError())
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"--no-interactive"}, args...)...)
	cmd.Dir = cwd
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	require.NoError(t, cmd.Start())
	run := &runningStackit{process: cmd.Process, done: make(chan struct{})}
	go func() {
		if err := cmd.Wait(); err != nil {
			run.err = fmt.Errorf("%w: %s", err, output.String())
		}
		close(run.done)
	}()
	t.Cleanup(func() {
		select {
		case <-run.done:
		default:
			_ = cmd.Process.Kill()
			<-run.done
		}
	})
	return run
}

func (r *runningStackit) succeeds(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
		require.NoError(t, r.err)
	case <-time.After(12 * time.Second):
		t.Fatal("Stackit did not finish")
	}
}

type pausedHook struct {
	ready   string
	release string
}

func newPausedHook(t *testing.T) pausedHook {
	t.Helper()
	dir := t.TempDir()
	return pausedHook{ready: filepath.Join(dir, "ready"), release: filepath.Join(dir, "release")}
}

func (p pausedHook) command() string {
	return fmt.Sprintf(": > %q; while test ! -f %q; do sleep 0.025; done",
		filepath.ToSlash(p.ready), filepath.ToSlash(p.release))
}

func (p pausedHook) wait(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(p.ready)
		return err == nil
	}, 8*time.Second, 10*time.Millisecond, "hook did not start")
}

func (p pausedHook) finish(t *testing.T) {
	t.Helper()
	require.NoError(t, os.WriteFile(p.release, nil, 0o600))
}

func TestWorktreeCreateHooksReleaseOwnership(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"wt", "create", "with-hook"},
		{"create", "-w", "with-hook"},
	} {
		t.Run(strings.Join(args[:len(args)-1], "_"), func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.SetWorktreeBasePath(t.TempDir()).Run("wt create victim")
			victim := sh.GetWorktreePath("victim")
			pause := newPausedHook(t)
			command := pause.command()
			writeProjectConfig(t, sh.Dir(), fmt.Sprintf("hooks:\n  post-worktree-create:\n    - %q\n", command))
			sh.Git("add .stackit.yaml").Git("commit -m 'add worktree hook'")
			addApprovedHook(t, sh.Dir(), command)

			outer := startStackit(t, sh.Dir(), args...)
			// Release even if the concurrent command fails.
			defer pause.finish(t)
			pause.wait(t)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			binary := testhelpers.GetSharedBinaryPath()
			remove := exec.CommandContext(ctx, binary, "--no-interactive", "wt", "remove", "victim")
			remove.Dir = sh.Dir()
			out, err := remove.CombinedOutput()
			require.NoError(t, err, "%s", out)
			require.NoDirExists(t, victim)
			pause.finish(t)
			outer.succeeds(t)
			require.DirExists(t, sh.GetWorktreePath("with-hook"))
		})
	}
}

func TestWorktreeCreateHooksProtectCheckoutFromCleanup(t *testing.T) {
	t.Parallel()
	sh, pause, path := setupPausedPostCreateHook(t, "")
	outer := startStackit(t, sh.Dir(), "wt", "create", "with-hook")
	defer pause.finish(t)
	pause.wait(t)

	sh.RunExpectError("wt remove with-hook --force").OutputContains("post-worktree-create")
	sh.RunExpectError("wt detach with-hook --force").OutputContains("post-worktree-create")
	sh.Run("wt prune --dry-run").OutputContains("Skipped with-hook: active worktree session")
	sh.Run("wt prune").OutputContains("Skipped with-hook: active worktree session")
	sh.Run("sync").OutputContains("active worktree session").OutputContains("post-worktree-create")
	require.DirExists(t, path.String())

	pause.finish(t)
	outer.succeeds(t)
	sh.Run("wt prune").OutputContains("Pruned with-hook")
	require.NoDirExists(t, path.String())
}

func TestWorktreeCreateHookCancellation(t *testing.T) {
	t.Parallel()
	sh, pause, path := setupPausedPostCreateHook(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer pause.finish(t)
	root := cli.NewRootCmd("test", "test", "test")
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"--no-interactive", "--cwd", sh.Dir(), "wt", "create", "with-hook"})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()

	pause.wait(t)
	sh.Run("sync").OutputContains("active worktree session")
	require.DirExists(t, path.String())
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(8 * time.Second):
		t.Fatal("canceled hook did not return")
	}
	require.Nil(t, session.Read(path))
	sh.Run("wt prune").OutputContains("Pruned with-hook")
	require.NoDirExists(t, path.String())
}

func TestWorktreeCreateHookLauncherCrash(t *testing.T) {
	t.Parallel()
	childFinished := filepath.Join(t.TempDir(), "finished")
	sh, pause, path := setupPausedPostCreateHook(t, fmt.Sprintf("; : > %q", filepath.ToSlash(childFinished)))
	outer := startStackit(t, sh.Dir(), "wt", "create", "with-hook")
	defer pause.finish(t)
	pause.wait(t)
	require.NoError(t, outer.process.Kill())
	require.Eventually(t, func() bool {
		r := session.Read(path)
		return r != nil && r.State == session.Interrupted
	}, 8*time.Second, 10*time.Millisecond)
	sh.Run("sync").OutputContains("interrupted worktree session")
	sh.Run("wt prune").OutputContains("interrupted worktree session")
	require.DirExists(t, path.String())
	require.NoFileExists(t, childFinished)

	pause.finish(t)
	select {
	case <-outer.done:
		require.Error(t, outer.err)
	case <-time.After(8 * time.Second):
		t.Fatal("orphaned hook did not finish")
	}
	require.FileExists(t, childFinished)
	sh.Run("sync").OutputContains("interrupted worktree session")
	sh.Run("wt prune").OutputContains("interrupted worktree session")
	require.DirExists(t, path.String())
	sh.Run("wt remove with-hook --force")
	require.NoDirExists(t, path.String())
}

func setupPausedPostCreateHook(t *testing.T, suffix string) (*TestShell, pausedHook, git.WorktreePath) {
	t.Helper()
	sh := NewTestShellInProcess(t, WithRemote())
	base := t.TempDir()
	sh.SetWorktreeBasePath(base)
	pause := newPausedHook(t)
	command := pause.command() + suffix
	writeProjectConfig(t, sh.Dir(), fmt.Sprintf("hooks:\n  post-worktree-create:\n    - %q\n", command))
	sh.Git("add .stackit.yaml").Git("commit -m 'add worktree hook'")
	addApprovedHook(t, sh.Dir(), command)
	return sh, pause, git.WorktreePath(filepath.Join(base, "with-hook"))
}

func TestWorktreeWaitsForSlowGitHook(t *testing.T) {
	t.Parallel()
	sh := NewTestShellInProcess(t)
	sh.SetWorktreeBasePath(t.TempDir()).Run("wt create victim").Run("wt create writer")
	victim := sh.GetWorktreePath("victim")
	writer := sh.InWorktree(sh.GetWorktreePath("writer"))
	writer.WriteFile("file", "draft")
	pause := newPausedHook(t)
	binary := testhelpers.GetSharedBinaryPath()
	require.NoError(t, testhelpers.GetBinaryError())
	reply := filepath.Join(t.TempDir(), "reply")
	// Git cannot finish the commit until this hook exits. The nested command
	// must try its lock once and let the hook proceed if it is busy.
	hook := fmt.Sprintf("#!/bin/sh\n%q --no-interactive wt remove victim > %q 2>&1\n%s\n",
		filepath.ToSlash(binary), filepath.ToSlash(reply), pause.command())
	require.NoError(t, os.WriteFile(filepath.Join(sh.Dir(), ".git", "hooks", "pre-commit"), []byte(hook), 0o755))

	outer := startStackit(t, writer.Dir(), "create", "topic", "-m", "topic")
	defer pause.finish(t)
	pause.wait(t)
	nested, err := os.ReadFile(reply)
	require.NoError(t, err)
	require.Contains(t, string(nested), "Use a Stackit lifecycle hook")
	require.DirExists(t, victim)

	remove := startStackit(t, sh.Dir(), "wt", "remove", "victim")
	select {
	case <-remove.done:
		t.Fatalf("remove finished while Git held the reservation: %v", remove.err)
	case <-time.After(5250 * time.Millisecond):
	}
	require.DirExists(t, victim)
	pause.finish(t)
	outer.succeeds(t)
	remove.succeeds(t)
	require.NoDirExists(t, victim)
	writer.OnBranch("topic")
}
