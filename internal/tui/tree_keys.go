package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/sahilm/fuzzy"
)

type previousBranchMsg struct{ origin, name string }

// TreeAction is dispatched by the CLI after Bubble Tea restores the terminal.
type TreeAction int

const (
	TreeBrowse TreeAction = iota
	TreeCheckout
	TreeOpenPR
)

// Action returns the explicit command and exact branch selected by the user.
func (m *TreeModel) Action() (TreeAction, string) { return m.requestedAction, m.selectedBranch }

func (m *TreeModel) handleTreeKey(msg tea.KeyPressMsg) tea.Cmd {
	if msg.String() == KeyCtrlC {
		m.canceled = true
		return tea.Quit
	}
	if m.inSearchMode {
		return m.searchKey(msg)
	}
	switch {
	case msg.String() == "?" || (m.showHelp && msg.String() == KeyEsc):
		m.showHelp = !m.showHelp
		m.renderTree()
	case m.mode == TreeModeView && (msg.String() == "c" || msg.String() == "o"):
		if !m.hasSelection() {
			return nil
		}
		m.requestedAction = TreeCheckout
		if msg.String() == "o" {
			m.requestedAction = TreeOpenPR
		}
		return tea.Quit
	case m.previousBranch != nil && msg.String() == "-":
		origin, lookup := m.selectedBranch, m.previousBranch
		return func() tea.Msg { return previousBranchMsg{origin, lookup()} }
	case m.previousBranch != nil && msg.String() == "f":
		m.showRef = !m.showRef
		m.renderTree()
	case m.previousBranch != nil && msg.String() == "s":
		if m.startBranch() == m.trunkName {
			if m.currentBranch == m.trunkName {
				return nil
			}
			m.focusBranch = m.currentBranch
		} else {
			m.focusBranch = ""
		}
		m.invalidateTreeCache()
		m.renderTree()
		if !m.hasSelection() {
			return m.jump(m.currentBranch)
		}
	case msg.String() == "]":
		for i := 1; i <= len(m.branches); i++ {
			name := m.branches[(m.selectedIndex+i)%len(m.branches)].Name
			if m.renderer.IsStackRoot(name) && m.selectable(name) {
				return m.jump(name)
			}
		}
	case msg.String() == ".":
		return m.jump(m.currentBranch)
	case msg.String() == "t":
		return m.jump(m.trunkName)
	case key.Matches(msg, m.treeKeys.Cancel):
		m.canceled = true
		return tea.Quit
	case key.Matches(msg, m.treeKeys.Search):
		m.inSearchMode = true
		m.searchOrigin = m.selectedBranch
		if len(m.collapsed) > 0 {
			m.savedCollapsed = m.collapsed
			m.collapsed = make(map[string]bool)
			m.invalidateTreeCache()
			m.renderTree()
		}
		return m.search("")
	case key.Matches(msg, m.treeKeys.Up):
		return m.moveCursor(-1)
	case key.Matches(msg, m.treeKeys.Down):
		return m.moveCursor(1)
	case m.mode == TreeModeSelect && key.Matches(msg, m.selectKeys.Select):
		if m.hasSelection() {
			return tea.Quit
		}
	case key.Matches(msg, m.treeKeys.Expand):
		if m.selectedBranch != "" {
			m.collapsed[m.selectedBranch] = !m.collapsed[m.selectedBranch]
			m.invalidateTreeCache()
			m.renderTree()
		}
	}
	return nil
}

func (m *TreeModel) searchKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case KeyEsc:
		m.selectedBranch = m.searchOrigin
		return m.endSearch()
	case KeyUp:
		return m.moveCursor(-1)
	case KeyDown:
		return m.moveCursor(1)
	case "backspace":
		_, n := utf8.DecodeLastRuneInString(m.searchQuery)
		return m.search(m.searchQuery[:len(m.searchQuery)-n])
	case KeyEnter:
		if !m.hasSelection() {
			return nil
		}
		if m.mode == TreeModeSelect {
			return tea.Quit
		}
		return m.endSearch()
	default:
		if text := msg.Key().Text; text != "" {
			return m.search(m.searchQuery + text)
		}
	}
	return nil
}

func (m *TreeModel) hasSelection() bool {
	return m.selectedIndex >= 0 && m.selectedIndex < len(m.branches) &&
		m.branches[m.selectedIndex].Name == m.selectedBranch && m.selectable(m.selectedBranch)
}

func (m *TreeModel) selectable(name string) bool {
	return name != "" && !m.nonSelectable[name] && (!m.inSearchMode || m.searchMatches[name])
}

func (m *TreeModel) moveCursor(delta int) tea.Cmd {
	n := len(m.branches)
	for step := 1; step <= n; step++ {
		i := (m.selectedIndex + step*delta + n) % n
		if name := m.branches[i].Name; m.selectable(name) {
			m.selectedBranch = name
			m.selectedIndex = i
			m.renderTree()
			return m.scheduleValidation(name)
		}
	}
	return nil
}

func (m *TreeModel) endSearch() tea.Cmd {
	if m.savedCollapsed != nil {
		m.collapsed = m.savedCollapsed
		m.savedCollapsed = nil
		m.renderer.Reveal(m.selectedBranch, m.collapsed)
	}
	m.inSearchMode = false
	m.searchMatches = nil
	m.searchQuery = ""
	m.invalidateTreeCache()
	m.renderTree()
	return m.scheduleValidation(m.selectedBranch)
}

// Rank the initial selection by relevance, then use tree order for arrows.
// A failed search clears the cursor so Enter cannot choose the old result.
func (m *TreeModel) search(query string) tea.Cmd {
	m.searchQuery = query
	names := make([]string, 0, len(m.branches))
	m.searchMatches = make(map[string]bool, len(m.branches))
	for _, b := range m.branches {
		if !m.nonSelectable[b.Name] {
			names = append(names, b.Name)
		}
	}
	m.selectedBranch = ""
	if query == "" {
		for _, name := range names {
			m.searchMatches[name] = true
		}
		m.selectedBranch = m.searchOrigin
	} else {
		for _, name := range names {
			ann := m.renderer.Annotations[name]
			if ann.PRNumber != nil && query == fmt.Sprintf("#%d", *ann.PRNumber) {
				m.searchMatches[name] = true
				if m.selectedBranch == "" {
					m.selectedBranch = name
				}
			}
			if ann.Scope != "" && strings.Contains(strings.ToLower(ann.Scope), strings.ToLower(query)) {
				m.searchMatches[name] = true
			}
		}
		for _, match := range fuzzy.Find(query, names) {
			m.searchMatches[match.Str] = true
			if m.selectedBranch == "" {
				m.selectedBranch = match.Str
			}
		}
		if m.selectedBranch == "" {
			for _, name := range names {
				if m.searchMatches[name] {
					m.selectedBranch = name
					break
				}
			}
		}
	}
	m.invalidateTreeCache()
	m.renderTree()
	if m.selectedBranch == "" {
		m.validationPending = false
		return nil
	}
	return m.scheduleValidation(m.selectedBranch)
}

func (m *TreeModel) jump(name string) tea.Cmd {
	if !m.selectable(name) {
		return nil
	}
	if len(m.collapsed) > 0 {
		m.renderer.Reveal(name, m.collapsed)
		m.invalidateTreeCache()
		m.renderTree()
	}
	for _, b := range m.branches {
		if b.Name == name {
			m.selectedBranch = name
			m.renderTree()
			return m.scheduleValidation(name)
		}
	}
	return nil
}
