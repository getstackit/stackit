package split

import (
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/getstackit/stackit/internal/tui/core"
)

// Model lets the user choose a split type. The action drives the remaining prompts.
type Model struct {
	core.BaseModel
	help           help.Model
	keys           KeyMap
	styles         Styles
	availableTypes []TypeChoice
	typeCursor     int
	result         Result
}

// NewModel creates a split type picker.
func NewModel(choices []TypeChoice) *Model {
	return &Model{
		help:           help.New(),
		keys:           DefaultKeyMap,
		styles:         DefaultStyles(),
		availableTypes: choices,
	}
}

// Init implements tea.Model
func (m *Model) Init() tea.Cmd {
	m.SignalReady()
	return m.InitSpinner()
}

// Update implements tea.Model
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Handle common messages first
	if handled, cmd := m.HandleCommonMsg(msg); handled {
		// HandleCommonMsg also reports "handled" for spinner ticks; only a
		// ctrl+c/q keypress should be treated as a cancel.
		if _, isKey := msg.(tea.KeyPressMsg); isKey {
			m.MarkDone()
			m.result.Canceled = true
			return m, tea.Quit
		}
		return m, cmd
	}

	press, ok := msg.(tea.KeyPressMsg)
	if !ok || m.Done || len(m.availableTypes) == 0 {
		return m, nil
	}

	switch {
	case key.Matches(press, m.keys.Up):
		m.moveCursor(-1)
	case key.Matches(press, m.keys.Down):
		m.moveCursor(1)
	case key.Matches(press, m.keys.Select):
		if m.availableTypes[m.typeCursor].Available {
			m.result.Style = m.availableTypes[m.typeCursor].Style
			m.MarkDone()
			return m, tea.Quit
		}
	case key.Matches(press, m.keys.Cancel):
		m.MarkDone()
		m.result.Canceled = true
		return m, tea.Quit
	}
	return m, nil
}

func (m *Model) moveCursor(step int) {
	for i := m.typeCursor + step; i >= 0 && i < len(m.availableTypes); i += step {
		if m.availableTypes[i].Available {
			m.typeCursor = i
			return
		}
	}
}

// View implements tea.Model
func (m *Model) View() tea.View {
	if m.Done {
		return tea.NewView("")
	}
	var sb strings.Builder

	sb.WriteString(m.styles.Header.Title.Render("How would you like to split this branch?"))
	sb.WriteString("\n\n")

	for i, choice := range m.availableTypes {
		cursor := "  "
		if i == m.typeCursor {
			cursor = m.styles.Selection.Cursor.Render("> ")
		}

		label := choice.Label
		desc := m.styles.Common.Dim.Render(" - " + choice.Description)

		if !choice.Available {
			label = m.styles.Selection.Unselected.Render(label)
			desc = m.styles.Selection.Unselected.Render(" (not available)")
		} else if i == m.typeCursor {
			label = m.styles.Selection.Cursor.Render(label)
		}

		sb.WriteString(cursor + label + desc + "\n")
	}

	sb.WriteString("\n")
	sb.WriteString(m.help.View(m.keys))

	return tea.NewView(m.styles.Layout.Container.Render(sb.String()))
}

// Result returns the selected style and cancellation status
func (m *Model) Result() Result {
	return m.result
}
