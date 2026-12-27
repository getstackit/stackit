package integration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Hunks are re-applied as patches, so a dropped carriage return makes the patch
// miss its context in a CRLF file, or silently rewrites a new file to LF.
func TestHunkCommandsPreserveCRLF(t *testing.T) {
	t.Parallel()

	const (
		before = "one\r\ntwo\r\nthree\r\n"
		after  = "one\r\nTWO\r\nthree\r\n"
	)

	t.Run("absorb amends a CRLF file", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)
		sh.WriteFile("crlf.txt", before).
			Run("create feature -m 'Add file'").
			WriteFile("crlf.txt", after).
			Run("absorb --force")
		require.Equal(t, after, sh.Git("show feature:crlf.txt").Output())
		require.Empty(t, sh.gitStatus())
	})

	t.Run("split --as-sibling keeps CRLF in modified and new files", func(t *testing.T) {
		t.Parallel()
		sh := NewTestShellInProcess(t)
		sh.WriteFile("crlf.txt", before).
			Git("commit -m base").
			WriteFile("crlf.txt", after).
			WriteFile("new.txt", before).
			WriteFile("other.txt", "other\n").
			Run("create feature -m 'Change files'").
			Run("split --by-file crlf.txt,new.txt --as-sibling --name extracted")
		require.Equal(t, after, sh.Git("show extracted:crlf.txt").Output())
		require.Equal(t, before, sh.Git("show extracted:new.txt").Output())
	})
}
