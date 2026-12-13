package foreach

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestTruncateSummary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "short passes through", input: "ok", want: "ok"},
		{name: "exact width passes through", input: strings.Repeat("a", 50), want: strings.Repeat("a", 50)},
		{name: "long ascii gets ellipsis", input: strings.Repeat("a", 60), want: strings.Repeat("a", 47) + "..."},
		{
			// "✓" is three bytes; a byte cut at 47 lands inside the first one.
			name:  "multi-byte runes are not split",
			input: strings.Repeat("a", 46) + strings.Repeat("✓", 10),
			want:  strings.Repeat("a", 46) + "✓...",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := truncateSummary(tt.input)
			require.True(t, utf8.ValidString(got), "summary %q is not valid UTF-8", got)
			require.LessOrEqual(t, ansi.StringWidth(got), summaryMaxWidth)
			require.Equal(t, tt.want, got)
		})
	}
}
