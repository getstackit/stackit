package mergereport

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/mergestatus"
)

func TestBrowseAndRefresh(t *testing.T) {
	t.Parallel()
	root := mergestatus.Entry{Number: 3, Branch: "feature", Title: "wire API", State: mergestatus.Ready}
	child := mergestatus.Entry{Number: 4, Branch: "test", Base: "feature", Parent: 3, Depth: 1, State: mergestatus.Waiting, Threads: 2, Title: "test\n\x1b[31mAPI"}
	entries := []mergestatus.Entry{root, child}
	data := result{report: mergestatus.Report{Stacks: []mergestatus.Stack{{Root: "feature", PRCount: 2, Entries: entries, Drainable: 2}}}}
	m := &model{load: func() tea.Msg { return data }}
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 20})
	m.Update(m.Init()())
	require.True(t, m.View().AltScreen)
	require.Contains(t, m.View().Content, "st get 3")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	view := ansi.Strip(m.View().Content)
	require.Contains(t, view, "test → feature")
	require.Contains(t, view, "waiting on #3 · 2 unresolved")
	require.Contains(t, view, "test API")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'r'})
	require.NotNil(t, cmd)
	_, again := m.Update(tea.KeyPressMsg{Code: 'r'})
	require.Nil(t, again)
	data.report.Stacks[0].Entries = []mergestatus.Entry{child}
	m.Update(cmd())
	require.Equal(t, 0, m.cursor)
	require.Contains(t, m.View().Content, "test → feature")
	_, quit := m.Update(tea.KeyPressMsg{Code: 'q'})
	require.IsType(t, tea.QuitMsg{}, quit())
}

func TestViewport(t *testing.T) {
	t.Parallel()
	m := &model{}
	m.Update(tea.WindowSizeMsg{Width: 38, Height: 9})
	m.Update(result{report: mergestatus.Report{Warning: "GitHub unavailable"}})
	require.Contains(t, m.View().Content, "GitHub unavailable")
	require.Contains(t, m.View().Content, "No active stacks")
	entries := make([]mergestatus.Entry, 30)
	for i := range entries {
		entries[i] = mergestatus.Entry{Branch: strings.Repeat("界", 80), State: mergestatus.Unpublished}
	}
	entries[29].Branch = "last"
	m.Update(result{report: mergestatus.Report{Stacks: []mergestatus.Stack{{Entries: entries}}}})
	for range 32 {
		m.Update(tea.KeyPressMsg{Code: 'j'})
	}
	require.Contains(t, m.View().Content, "last")
	for _, size := range []tea.WindowSizeMsg{{Width: 38, Height: 9}, {Width: 5, Height: 2}} {
		m.Update(size)
		lines := strings.Split(m.View().Content, "\n")
		require.LessOrEqual(t, len(lines), size.Height)
		for _, line := range lines {
			require.LessOrEqual(t, ansi.StringWidth(line), size.Width)
		}
	}
}
