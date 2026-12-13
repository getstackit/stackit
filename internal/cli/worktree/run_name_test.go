package worktree

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestGeneratedRunWorktreeName(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 13, 11, 8, 0, 0, time.UTC)
	const suffix = "-20261213-110800-000000000"

	tests := []struct {
		name    string
		command string
		prefix  string
	}{
		{name: "plain command", command: "claude", prefix: "claude"},
		{name: "path keeps base name", command: "/usr/local/bin/codex", prefix: "codex"},
		{name: "invalid characters collapse", command: "my agent!!v2", prefix: "my-agent-v2"},
		{name: "empty falls back", command: "  ", prefix: generatedRunWorktreeFallbackName},
		{name: "long ascii truncates", command: strings.Repeat("a", 40), prefix: strings.Repeat("a", 32)},
		{
			// 31 ASCII bytes then a two-byte rune: a byte cut at 32 would
			// split "é" and leave invalid UTF-8.
			name:    "long non-ascii truncates on rune boundary",
			command: strings.Repeat("a", 31) + "ééé",
			prefix:  strings.Repeat("a", 31) + "é",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := generatedRunWorktreeName(tt.command, now)
			require.True(t, utf8.ValidString(got), "name %q is not valid UTF-8", got)
			require.Equal(t, tt.prefix+suffix, got)
		})
	}
}
