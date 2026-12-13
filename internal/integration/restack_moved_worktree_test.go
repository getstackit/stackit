package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRestackMovedWorktree(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"plain", "managed"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			base := t.TempDir()
			sh.SetWorktreeBasePath(base)

			// Both checkouts hold the tip. Only a managed checkout holds
			// the entire stack, including the parent below it.
			path := filepath.Join(base, "plain")
			stack := sh
			if kind == "managed" {
				sh.Run("worktree create managed")
				path = sh.GetWorktreePath("managed")
				stack = sh.InWorktree(path)
			}
			stack.WriteFile("parent.txt", "parent").Run("create parent -m 'parent'")
			stack.WriteFile("tip.txt", "tip").Run("create tip -m 'tip'")
			if kind == "plain" {
				sh.Checkout("main").Git("worktree add " + path + " tip")
			}
			sh.InWorktree(path).WriteUnstaged("tip.txt", "work in progress")
			sh.WriteFile("other.txt", "other").Run("create other -m 'other'")
			sh.Checkout("main").Commit("advance.txt", "advance trunk")
			tip := strings.TrimSpace(sh.Git("rev-parse tip").Output())
			parent := strings.TrimSpace(sh.Git("rev-parse parent").Output())

			moved := filepath.Join(base, "moved")
			require.NoError(t, os.Rename(path, moved))
			sh.Run("restack --all-stacks").OutputContains("git worktree repair")

			require.Equal(t, tip, strings.TrimSpace(sh.Git("rev-parse tip").Output()))
			if kind == "managed" {
				require.Equal(t, parent, strings.TrimSpace(sh.Git("rev-parse parent").Output()))
			} else {
				sh.Git("merge-base --is-ancestor main parent")
			}
			// Restacking an unrelated stack must not prune the registration
			// behind the moved checkout, even during temporary validation.
			sh.Git("merge-base --is-ancestor main other")
			sh.Git("-C " + moved + " status --porcelain").OutputContains("tip.txt")
			data, err := os.ReadFile(filepath.Join(moved, "tip.txt"))
			require.NoError(t, err)
			require.Equal(t, "work in progress", string(data))
		})
	}
}

func TestRestackDeletedWorktreeRecovery(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"plain", "managed"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			base := t.TempDir()
			sh.SetWorktreeBasePath(base)
			path := filepath.Join(base, kind)
			stack := sh
			if kind == "managed" {
				sh.Run("worktree create managed")
				path = sh.GetWorktreePath("managed")
				stack = sh.InWorktree(path)
			}
			stack.WriteFile("parent.txt", "parent").Run("create parent -m 'parent'")
			stack.WriteFile("tip.txt", "tip").Run("create tip -m 'tip'")
			stack.Checkout("parent")
			if kind == "plain" {
				sh.Checkout("main").Git("worktree add " + path + " parent")
			}
			sh.Checkout("main").Commit("advance.txt", "advance trunk")
			before := sh.Git("rev-parse parent tip").Output()
			require.NoError(t, os.RemoveAll(path))

			sh.Run("restack --all-stacks").OutputContains("git worktree remove")
			require.Equal(t, before, sh.Git("rev-parse parent tip").Output())

			sh.Git("worktree remove " + path).Run("restack --all-stacks")
			sh.Git("merge-base --is-ancestor main parent")
			sh.Git("merge-base --is-ancestor parent tip")
		})
	}
}
