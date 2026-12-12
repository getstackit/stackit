package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/tui/components/tree"
	"github.com/getstackit/stackit/internal/tui/keys"
)

func testNavigator(mode TreeMode) *TreeModel {
	m := &TreeModel{renderer: tree.NewRenderer(tree.NewMockTreeData()), mode: mode, inline: mode == TreeModeSelect,
		treeKeys: keys.DefaultTree, selectKeys: keys.DefaultSelect, trunkName: "main", currentBranch: "main", selectedBranch: "main", collapsed: map[string]bool{}}
	m.Update(tea.WindowSizeMsg{Height: 5, Width: 80})
	return m
}
func typeTreeText(m *TreeModel, s string) {
	for _, r := range s {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}
func TestTreeSearchNavigation(t *testing.T) {
	t.Parallel()
	for _, mode := range []TreeMode{TreeModeView, TreeModeSelect} {
		m := testNavigator(mode)
		typeTreeText(m, "/ft")
		require.Len(t, m.searchMatches, 2)
		require.Contains(t, m.View().Content, "2 matches")
		start := m.selectedBranch
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		require.NotEqual(t, start, m.selectedBranch)
		require.NotEqual(t, "main", m.selectedBranch)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		require.Equal(t, "main", m.selectedBranch)
		typeTreeText(m, "/ft2界")
		require.Empty(t, m.selectedBranch)
		_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		require.Nil(t, cmd)
		m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
		require.Equal(t, "feature-2", m.selectedBranch)
		require.Contains(t, m.View().Content, "1 match ·")
		require.Contains(t, m.View().Content, "feature-2")
		_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if mode == TreeModeSelect {
			require.NotNil(t, cmd)
			require.IsType(t, tea.Quit(), cmd())
		} else {
			require.Nil(t, cmd)
			require.False(t, m.inSearchMode)
		}
	}
}
func TestTreeSearchSkipsDisabledBranches(t *testing.T) {
	t.Parallel()
	m := testNavigator(TreeModeSelect)
	m.nonSelectable = map[string]bool{"feature-1": true}
	typeTreeText(m, "/feat")
	require.Equal(t, "feature-2", m.selectedBranch)
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Equal(t, "feature-2", m.selectedBranch)
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	require.NotNil(t, cmd)
	require.True(t, m.canceled)
}

func TestNavigatorShortcuts(t *testing.T) {
	t.Parallel()
	m := testNavigator(TreeModeView)
	m.Update(tea.WindowSizeMsg{Width: 48, Height: 8})
	typeTreeText(m, "?")
	require.Contains(t, m.View().Content, "next stack")
	typeTreeText(m, "?]")
	require.Equal(t, "feature-1", m.selectedBranch)
	typeTreeText(m, "t")
	require.Equal(t, "main", m.selectedBranch)
	typeTreeText(m, "/ft2")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	typeTreeText(m, "c")
	action, name := m.Action()
	require.Equal(t, TreeCheckout, action)
	require.Equal(t, "feature-2", name)
	selector := testNavigator(TreeModeSelect)
	typeTreeText(selector, "co")
	action, _ = selector.Action()
	require.Equal(t, TreeBrowse, action)
}
func TestTreeJumpAndOpenPR(t *testing.T) {
	t.Parallel()
	m := testNavigator(TreeModeView)
	m.currentBranch = "feature-2"
	typeTreeText(m, ".o")
	action, name := m.Action()
	require.Equal(t, TreeOpenPR, action)
	require.Equal(t, "feature-2", name)
}

func TestHiddenSelectionNeverTriggersCheckout(t *testing.T) {
	t.Parallel()
	m := testNavigator(TreeModeSelect)
	m.selectedBranch = "hidden"
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Nil(t, cmd)
	m.mode = TreeModeView
	typeTreeText(m, "c")
	action, _ := m.Action()
	require.Equal(t, TreeBrowse, action)
}

func TestSearchRevealsCollapsedResults(t *testing.T) {
	t.Parallel()
	m := testNavigator(TreeModeView)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Len(t, m.branches, 1)
	typeTreeText(m, "/ft2")
	require.Equal(t, "feature-2", m.selectedBranch)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.Len(t, m.branches, 1)
	typeTreeText(m, "/ft2")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, m.hasSelection())
	require.Equal(t, "feature-2", m.selectedBranch)
}
