// Package absorbreview presents staged edits and their destinations.
package absorbreview

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/getstackit/stackit/internal/actions/absorb"
	"github.com/getstackit/stackit/internal/errors"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui/core"
	"github.com/getstackit/stackit/internal/tui/style"
)

type absorbRow struct {
	label    string
	lines    []string
	choices  []absorb.Destination
	choice   int
	previous int
}

type absorbReview struct {
	core.BaseModel
	rows           []absorbRow
	cursor, offset int
}

func newAbsorbReview(items []absorb.Proposal, tips []absorb.Destination) *absorbReview {
	m := &absorbReview{BaseModel: core.BaseModel{Width: 88, Height: 24}}
	firstMissing := -1
	for i, p := range items {
		h := p.Hunk
		label := fmt.Sprintf("%s:%d", h.File, h.NewStart)
		if h.IsNewFile {
			label = h.File + " (new)"
		}
		// Drop carriage returns from CRLF files; they would move the cursor mid-render.
		content := strings.ReplaceAll(strings.TrimSuffix(h.Content, "\n"), "\r", "")
		row := absorbRow{label: label, lines: strings.Split(content, "\n"), choices: []absorb.Destination{{Branch: "Leave staged"}}}
		if p.SHA != "" {
			row.choices = append(row.choices, absorb.Destination{Branch: p.Branch, SHA: p.SHA})
			row.choice = 1
		} else if firstMissing < 0 {
			firstMissing = i
		}
		for _, tip := range tips {
			if tip.SHA != p.SHA {
				row.choices = append(row.choices, tip)
			}
		}
		row.previous = min(1, len(row.choices)-1)
		m.rows = append(m.rows, row)
	}
	m.cursor = max(0, firstMissing)
	return m
}

func (m *absorbReview) Init() tea.Cmd { m.SignalReady(); return nil }

func (m *absorbReview) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if handled, cmd := m.HandleCommonMsg(msg); handled {
		return m, cmd
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	row := &m.rows[m.cursor]
	switch key.String() {
	case core.KeyEsc:
		return m, tea.Quit
	case core.KeyEnter:
		m.Done = true
		return m, tea.Quit
	case core.KeyUp, "k":
		m.cursor = max(0, m.cursor-1)
		m.offset = 0
	case core.KeyDown, "j":
		m.cursor = min(len(m.rows)-1, m.cursor+1)
		m.offset = 0
	case core.KeyLeft, "h":
		row.choice = (row.choice + len(row.choices) - 1) % len(row.choices)
	case core.KeyRight, "l":
		row.choice = (row.choice + 1) % len(row.choices)
	case "space", " ":
		if row.choice == 0 {
			row.choice = row.previous
		} else {
			row.previous = row.choice
			row.choice = 0
		}
	case "pgdown":
		m.offset = min(max(0, len(row.lines)-m.pageSize()), m.offset+m.pageSize())
	case "pgup":
		m.offset = max(0, m.offset-m.pageSize())
	}
	return m, nil
}

func (m *absorbReview) visibleRows() int { return min(len(m.rows), max(1, m.Height/3)) }
func (m *absorbReview) pageSize() int    { return max(1, min(15, m.Height-m.visibleRows()-9)) }

func (m *absorbReview) View() tea.View {
	if m.Done {
		return tea.NewView("")
	}
	header := style.DefaultHeaderStyles()
	help := style.DimStyle()
	status := style.DefaultStatusStyles()
	var b strings.Builder
	width := max(10, m.Width-5)
	write := func(s string) { b.WriteString(ansi.Truncate(s, width, "…")); b.WriteByte('\n') }
	write(header.Title.Render(fmt.Sprintf("Review destinations   %d / %d", m.cursor+1, len(m.rows))))
	write("")
	start := min(max(m.cursor-m.visibleRows()/2, 0), len(m.rows)-m.visibleRows())
	for i := start; i < start+m.visibleRows(); i++ {
		row := m.rows[i]
		target := row.choices[row.choice]
		dest := target.Branch
		if target.SHA != "" {
			dest += "  " + target.SHA[:min(8, len(target.SHA))]
		}
		line := ansi.Truncate(row.label, width/2, "…") + "  →  " + dest
		switch {
		case i == m.cursor:
			write(status.Active.Bold(true).Render("› " + line))
		case row.choice == 0:
			write(status.Warning.Render("  " + line))
		default:
			write("  " + line)
		}
	}
	write("")
	row := m.rows[m.cursor]
	offset := min(m.offset, max(0, len(row.lines)-m.pageSize()))
	for _, line := range row.lines[offset:min(len(row.lines), offset+m.pageSize())] {
		line = strings.ReplaceAll(ansi.Strip(line), "\t", "    ")
		switch {
		case strings.HasPrefix(line, "+"):
			write(status.Done.Render(line))
		case strings.HasPrefix(line, "-"):
			write(status.Error.Render(line))
		default:
			write(help.Render(line))
		}
	}
	write("")
	write(help.Render("↑↓ hunk   ←→ destination   space toggle   pgup/pgdn diff"))
	write(help.Render("enter continue   esc cancel"))
	return tea.NewView(lipgloss.NewStyle().Margin(0, 1).Render(b.String()))
}

// Prompt reviews editable hunks before the final confirmation.
func Prompt(items []absorb.Proposal, tips []absorb.Destination) ([]string, error) {
	if err := term.CheckInteractiveAllowed(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	m := newAbsorbReview(items, tips)
	if _, err := tea.NewProgram(m, tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout)).Run(); err != nil {
		return nil, err
	}
	if !m.Done {
		return nil, errors.ErrCanceled
	}
	choices := make([]string, len(m.rows))
	for i, row := range m.rows {
		choices[i] = row.choices[row.choice].SHA
	}
	return choices, nil
}
