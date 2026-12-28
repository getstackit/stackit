package style

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestRenderMarkdown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"# Release\n\n**Strong** and *soft*\nwords  \nnext", "Release\n\nStrong and soft words\nnext"},
		{"3. start\n4. finish\n   - more", "3. start\n4. finish\n   • more"},
		{"> - [x] done\n> - [ ] pending", "│ • [x] done\n│ • [ ] pending"},
		{"[guide](https://example.com) and <https://example.org>", "guide (https://example.com) and https://example.org"},
		{"![logo](image.png) &amp; ~~old~~", "logo & old"},
		{"| Job | Result |\n| --- | --- |\n| Build | OK |", "Job │ Result\nBuild │ OK"},
		{"~~~go\nif a < b {\n  **literal**\n}\n~~~", "    if a < b {\n      **literal**\n    }"},
		{"[query](https://example.com/?a=1&amp;b=2)", "query (https://example.com/?a=1&b=2)"},
		{"\x60one\ntwo\x60 and \\&amp;", "one two and &amp;"},
		{"- [x] done\n\n  detail\n- plain", "• [x] done\n  \n  detail\n• plain"},
		{"\x60a &amp; b\x60 and \\*literal\\*", "a &amp; b and *literal*"},
	} {
		require.Equal(t, tc.want, ansi.Strip(RenderMarkdown(tc.input)), tc.input)
	}
}

func TestMarkdownTerminalControls(t *testing.T) {
	t.Parallel()
	got := RenderMarkdown("a\x1b]52;c;payload\a &#27;[2J\n\n~~~\n\x1b[2J\n~~~")
	require.NotContains(t, got, "\x1b]")
	require.NotContains(t, got, "\x1b[2J")
	require.NotContains(t, got, "\a")
}

func TestMarkdownWrap(t *testing.T) {
	t.Parallel()
	for _, line := range strings.Split(RenderMarkdown("- **"+strings.Repeat("界", 90)+"**"), "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 80)
	}
}
