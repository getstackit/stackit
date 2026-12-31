// Package mergereport provides a read-only browser for merge status.
package mergereport

import (
	"context"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/getstackit/stackit/internal/mergestatus"
	"github.com/getstackit/stackit/internal/tui/core"
	"github.com/getstackit/stackit/internal/tui/style"
)

type result struct {
	report mergestatus.Report
	err    error
}

type row struct {
	stack *mergestatus.Stack
	entry mergestatus.Entry
}

type model struct {
	core.BaseModel
	load    tea.Cmd
	loading bool
	result
	rows   []row
	cursor int
}

func Run(ctx context.Context, load func(context.Context) (mergestatus.Report, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := &model{load: func() tea.Msg {
		report, err := load(ctx)
		return result{report, err}
	}}
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout)).Run()
	if err != nil {
		return err
	}
	return m.err
}

func (m *model) Init() tea.Cmd {
	m.SignalReady()
	m.loading = true
	return m.load
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if handled, cmd := m.HandleCommonMsg(msg); handled {
		return m, cmd
	}
	switch msg := msg.(type) {
	case result:
		m.loading = false
		m.result = msg
		if msg.err != nil {
			return m, tea.Quit
		}
		var previous mergestatus.Entry
		if len(m.rows) > 0 {
			previous = m.rows[m.cursor].entry
		}
		m.rows = nil
		m.cursor = 0
		for i := range msg.report.Stacks {
			s := &msg.report.Stacks[i]
			for _, e := range s.Entries {
				if e.Number == previous.Number && e.Branch == previous.Branch {
					m.cursor = len(m.rows)
				}
				m.rows = append(m.rows, row{s, e})
			}
		}
	case tea.KeyPressMsg:
		switch msg.String() {
		case core.KeyEsc:
			return m, tea.Quit
		case core.KeyDown, "j":
			if m.cursor+1 < len(m.rows) {
				m.cursor++
			}
		case core.KeyUp, "k":
			m.cursor = max(0, m.cursor-1)
		case "r":
			if !m.loading {
				m.loading = true
				return m, m.load
			}
		}
	}
	return m, nil
}

func colored(c string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(c)) }

func (r row) label(selected bool, width int) string {
	e := r.entry
	c := style.ColorWarning
	switch e.State {
	case mergestatus.Ready:
		c = style.ColorSuccess
	case mergestatus.Blocked:
		c = style.ColorError
	case mergestatus.Waiting:
		c = style.ColorAccent
	}
	marker := "  "
	if selected {
		marker = colored(style.ColorPrimary).Bold(true).Render("› ")
	}
	state := e.Detail()
	if e.State == mergestatus.Blocked {
		state = "blocked"
	}
	if e.State == mergestatus.Running {
		state = "running"
	}
	if e.Diverged {
		state += " ≠"
	}
	col := min(19, max(8, width/3))
	badge := colored(c).Width(col).Render(ansi.Truncate(state, col, "…"))
	indent := strings.Repeat("  ", min(e.Depth, 5))
	if e.Depth > 0 {
		indent += "↳ "
	}
	return marker + badge + " " + indent + lipgloss.NewStyle().Bold(selected).Render(e.Label())
}

func (r row) details() []string {
	s, e := r.stack, r.entry
	heading := s.Root + " · " + s.Status
	if s.Scope != "" {
		heading += " · " + s.Scope
	}
	if s.Drainable > 1 {
		heading += fmt.Sprintf(" · %d eligible to drain", s.Drainable)
	}
	refs := e.Branch + " → " + e.Base
	if e.Author != "" {
		refs += " · @" + e.Author
	}
	switch {
	case e.Fork:
		refs += " · fork"
	case !e.Local:
		refs += " · remote only"
	case e.Diverged:
		refs += " · local differs (base " + e.LocalBase + ")"
	}
	detail := e.Detail()
	if e.Parent != 0 && e.State != mergestatus.Waiting {
		detail += fmt.Sprintf(" · parent #%d", e.Parent)
	}
	if e.Threads > 0 || e.MoreThreads {
		count := fmt.Sprint(e.Threads)
		if e.MoreThreads {
			count += "+"
		}
		detail += " · " + count + " unresolved"
	}
	if e.ReviewDecision != "" {
		detail += " · " + string(e.ReviewDecision)
	}
	checks := ""
	if len(e.Failed) > 0 && e.Reason != "ci_failing" {
		checks += "Failed · " + strings.Join(e.Failed, ", ")
	}
	if len(e.Pending) > 0 && e.Reason != "ci_pending" {
		checks += "  Running · " + strings.Join(e.Pending, ", ")
	}
	if e.ChecksUnknown {
		checks += "  Checks incomplete"
	}
	lines := []string{heading, refs, detail}
	if checks != "" {
		lines = append(lines, strings.TrimSpace(checks))
	}
	if e.URL != "" {
		lines = append(lines, e.URL)
	}
	if next := s.Next(); next != "" {
		lines = append(lines, "Stack → "+next)
	}
	for i, line := range lines {
		lines[i] = "  " + mergestatus.Line(line)
	}
	lines[0] = colored(style.ColorAccent).Bold(true).Render(lines[0])
	return lines
}

func (m *model) View() tea.View {
	w, h := max(1, m.Width), max(1, m.Height)
	title := colored(style.ColorPrimary).Bold(true).Render("  Merge status")
	summary := m.report.Summary()
	if m.loading {
		summary = "Refreshing…"
	}
	lines := []string{title + "   " + summary}
	if m.report.Warning != "" {
		lines = append(lines, colored(style.ColorWarning).Render("  "+m.report.Warning))
	}
	help := "  ↑↓ / jk move   r refresh   q quit"
	if len(m.rows) > 0 {
		detail := m.rows[m.cursor].details()
		size := min(len(m.rows), max(1, h-len(lines)-len(detail)-3))
		start := min(max(0, m.cursor-size/2), len(m.rows)-size)
		lines = append(lines, "")
		for i := start; i < start+size; i++ {
			lines = append(lines, m.rows[i].label(i == m.cursor, w))
		}
		lines = append(lines, "")
		lines = append(lines, detail...)
		help += fmt.Sprintf("   %d/%d", m.cursor+1, len(m.rows))
	} else if !m.loading {
		lines = append(lines, "  No active stacks found.")
	}
	lines = append(lines, help)
	if h < 5 && len(m.rows) > 0 {
		lines = []string{m.rows[m.cursor].label(true, w), help}
	}
	lines = lines[:min(h, len(lines))]
	for i, s := range lines {
		lines[i] = ansi.Truncate(s, w, "…")
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	return v
}
