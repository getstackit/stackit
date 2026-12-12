package git

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseWorktreeStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input string
		want  WorktreeStatus
	}{
		{"", WorktreeStatus{}},
		{" M file\x00 D other\x00", WorktreeStatus{Unstaged: true, UnstagedCount: 2}},
		{"?? file\nname\x00", WorktreeStatus{Untracked: true}},
		{"!! ignored\x00", WorktreeStatus{}},
		{"RM target\x00?? source\nname\x00", WorktreeStatus{Staged: true, Unstaged: true, UnstagedCount: 1}},
		{"UU conflict\x00", WorktreeStatus{Staged: true, Unstaged: true, UnstagedCount: 1}},
		{" D deleted\x00", WorktreeStatus{Unstaged: true, UnstagedCount: 1}},
	} {
		got, err := parseWorktreeStatus(tc.input)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	for _, invalid := range []string{"bad", "x\x00", "R  target\x00", "??xfile\x00"} {
		_, err := parseWorktreeStatus(invalid)
		require.Error(t, err)
	}
}
