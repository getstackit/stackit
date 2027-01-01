package integration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUndoIgnoredFiles(t *testing.T) {
	t.Parallel()
	for _, collision := range []string{"checkout", "reset", "unrelated"} {
		t.Run(collision, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			sh.WriteFile(".gitignore", ".env\n")
			if collision == "reset" {
				sh.WriteUnstaged(".env", "tracked").Git("add -f .env")
			}
			sh.Run("create parent -m parent")
			if collision == "reset" {
				sh.Git("rm .env").Run("modify -m removed")
			} else {
				sh.WriteFile("child", "child").Run("create child -m child")
				if collision == "checkout" {
					// Only the live parent tracks .env. The saved tree does not.
					sh.Git("checkout parent").WriteUnstaged(".env", "tracked").
						Git("add -f .env").Git("commit -m tracked").Git("checkout child")
				}
			}
			before, parent := sh.revParse("HEAD"), sh.revParse("parent")
			sh.WriteUnstaged(".env", "local")
			if collision == "unrelated" {
				sh.Run("undo -y").OnBranch("parent")
			} else {
				sh.RunExpectError("undo -y")
				require.Equal(t, before, sh.revParse("HEAD"))
				require.Equal(t, parent, sh.revParse("parent"))
			}
			require.Equal(t, "local", sh.fileContent(".env"))
		})
	}
}
