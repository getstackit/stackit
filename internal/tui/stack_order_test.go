package tui

import (
	"testing"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/errors"
)

func TestOrderedSelection(t *testing.T) {
	t.Parallel()
	m := multiSelectModel{ordered: true, options: []string{"api", "web", "tests"}, prCounts: []int{1, 2, 3}, selected: map[int]bool{}, help: help.New(), keys: defaultMultiSelectKeys}
	press := func(code rune) { next, _ := m.Update(tea.KeyPressMsg{Code: code}); m = next.(multiSelectModel) }
	press(tea.KeyDown)
	press(tea.KeySpace)
	press(tea.KeyUp)
	press(tea.KeySpace)
	require.Equal(t, []int{1, 0}, m.order)
	require.Contains(t, m.View().Content, "3 PRs")
	press(tea.KeySpace)
	require.Equal(t, []int{1}, m.order)
	press('a')
	require.Equal(t, []int{1, 0, 2}, m.order)
	press('n')
	require.Empty(t, m.order)
	press('b')
	require.ErrorIs(t, m.err, errors.ErrBack)
}
