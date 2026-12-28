package integration

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Stackit parses `git diff` output and re-applies it as patches, so neither the
// user's diff settings nor Git's path quoting may change what it reads.
func TestHunkCommandsIgnoreUserDiffConfig(t *testing.T) {
	t.Parallel()

	const (
		before = "one\ntwo\nthree\n"
		after  = "one\nTWO\nthree\n"
	)

	tests := []struct {
		name   string
		file   string
		config []string // key, value
	}{
		{name: "non-ASCII path", file: "café.txt"},
		{name: "diff.noprefix", file: "file.txt", config: []string{"diff.noprefix", "true"}},
		{name: "diff.mnemonicPrefix", file: "file.txt", config: []string{"diff.mnemonicPrefix", "true"}},
		{name: "color.ui=always", file: "file.txt", config: []string{"color.ui", "always"}},
		{name: "color.diff=always", file: "file.txt", config: []string{"color.diff", "always"}},
		{name: "diff.external", file: "file.txt", config: []string{"diff.external", "true"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sh := NewTestShellInProcess(t)
			if tt.config != nil {
				require.NoError(t, sh.Scene().Repo.RunGitCommand(append([]string{"config"}, tt.config...)...))
			}
			// another.txt sorts first, so a header that is not understood would
			// attribute the second file's hunk to it.
			sh.WriteFile("another.txt", before).
				WriteFile(tt.file, before).
				Run("create feature -m 'Add files'").
				WriteFile("another.txt", "ONE\ntwo\nthree\n").
				WriteFile(tt.file, after).
				Run("absorb --force")

			for file, want := range map[string]string{"another.txt": "ONE\ntwo\nthree\n", tt.file: after} {
				got, err := sh.Scene().Repo.RunGitCommandAndGetOutput("show", "feature:"+file)
				require.NoError(t, err)
				require.Equal(t, want, got+"\n")
			}
			require.Empty(t, sh.gitStatus())
		})
	}
}
