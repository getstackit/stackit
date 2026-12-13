// Package submit provides a TUI component for displaying the progress of a stack submission.
package submit

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/getstackit/stackit/internal/tui/core"
)

// Model is the bubbletea model for submit progress.
// It embeds core.BaseModel for standard lifecycle handling.
type Model struct {
	waiting        bool
	core.BaseModel // Embedded for ReadySignaler interface
	Activity       string
	Items          []Item
	Warnings       []string      // formatted warning lines, rendered after the rows and persisted on exit
	Solo           bool          // single-branch submit — drop the count header and per-row name
	Verbose        bool          // retain the detailed final per-branch result list
	spinner        spinner.Model // lowercase for custom style
	Styles         Styles
}

// ProgressUpdateMsg is sent to update the status of a specific branch submission
type ProgressUpdateMsg struct {
	BranchName string
	Status     Status
	URL        string
	Err        error
}

// ActivityMsg labels work shared by the entire submission, such as the push.
type ActivityMsg struct{ Message string }

// WarningMsg surfaces a non-fatal warning for a branch (e.g. labels could not
// be applied). Warnings render below the progress rows and persist on exit.
type WarningMsg struct {
	BranchName string
	Warning    string
}

// ProgressCompleteMsg is sent when all submissions are finished.
type ProgressCompleteMsg struct {
	Failed  bool          // the overall operation can fail after PR creation succeeds
	Skipped int           // branches skipped in the plan, shown as "unchanged"
	Elapsed time.Duration // total run time; zero when unknown
}

// NewModel creates a new submit model
func NewModel(items []Item) *Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = DefaultStyles().SpinnerStyle

	return &Model{
		Items:   items,
		Verbose: true,
		spinner: s,
		Styles:  DefaultStyles(),
	}
}

// Init initializes the model.
func (m *Model) Init() tea.Cmd {
	// Signal that the program is ready to receive messages via BaseModel
	m.waiting = true
	m.SignalReady()
	return core.StartProgressTimer()
}

// Update handles messages and updates the model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Handle spinner ticks with our custom spinner BEFORE HandleCommonMsg
	if tickMsg, ok := msg.(spinner.TickMsg); ok {
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(tickMsg)
		return m, cmd
	}

	// Handle common messages via BaseModel (key events, window resize)
	if handled, cmd := m.HandleCommonMsg(msg); handled {
		return m, cmd
	}

	switch msg := msg.(type) {
	case core.ShowProgressMsg:
		m.waiting = false
		return m, m.spinner.Tick
	case ActivityMsg:
		m.Activity = msg.Message
		return m, nil

	case WarningMsg:
		name := Item{BranchName: msg.BranchName}.displayName()
		for _, item := range m.Items {
			if item.BranchName == msg.BranchName {
				name = item.displayName()
				break
			}
		}
		m.Warnings = append(m.Warnings, fmt.Sprintf("⚠️  %s: %s", name, msg.Warning))
		return m, nil

	case ProgressUpdateMsg:
		for i, item := range m.Items {
			if item.BranchName == msg.BranchName {
				m.Items[i].Status = msg.Status
				// Only update URL/Error if new values are provided (preserve existing)
				if msg.URL != "" {
					m.Items[i].URL = msg.URL
				}
				if msg.Err != nil {
					m.Items[i].Error = msg.Err
				}
				break
			}
		}
		return m, nil

	case ProgressCompleteMsg:
		m.Done = true
		summary := m.finalSummary(msg)
		if summary != "" {
			return m, tea.Sequence(
				tea.Printf("\n%s", summary),
				tea.Quit,
			)
		}
		return m, tea.Quit
	}

	return m, nil
}

// finalSummary is the output retained after the live display closes.
func (m *Model) finalSummary(msg ProgressCompleteMsg) string {
	var summary string
	if m.Verbose && !msg.Failed && !m.Canceling {
		summary = m.completionSummary()
		// The solo summary already names the single result; a count line
		// would just restate it.
		if !m.Solo && summary != "" {
			if closing := FormatClosingSummary(m.Items, msg.Skipped, msg.Elapsed); closing != "" {
				summary += "\n\n" + closing
			}
		}
	} else {
		summary = FormatOutcomeSummary(m.Items, msg.Elapsed)
		if msg.Failed {
			summary = markSubmitFailed(summary)
		}
		if rows := FormatFinalList(m.Items); rows != "" {
			summary = strings.TrimSpace(summary + "\n" + rows)
		}
		if len(m.Warnings) > 0 {
			if summary != "" {
				summary += "\n\n"
			}
			summary += strings.Join(m.Warnings, "\n")
		}
	}
	if msg.Failed || m.Canceling {
		for _, item := range m.Items {
			name := item.displayName()
			switch item.Status {
			case StatusPending:
				summary += "\n○ " + name + " — PR not attempted"
			case StatusSubmitting, StatusSyncing:
				summary += "\n? " + name + " — result unknown"
			}
		}
	}
	return strings.TrimSpace(summary)
}

// markSubmitFailed folds the operation failure into the outcome count line so
// the failure marker appears once: "✓ Opened 1 PR" becomes "✗ Submit failed:
// opened 1 PR". With no count line, the failure leads as its own line.
func markSubmitFailed(summary string) string {
	const failed = "✗ Submit failed"
	lines := strings.Split(summary, "\n")
	for i, line := range lines {
		rest, ok := strings.CutPrefix(line, "✓ ")
		if !ok {
			rest, ok = strings.CutPrefix(line, "✗ ")
		}
		if !ok || rest == "" {
			continue
		}
		lines[i] = failed + ": " + strings.ToLower(rest[:1]) + rest[1:]
		return strings.Join(lines, "\n")
	}
	return strings.TrimSpace(failed + "\n" + summary)
}

// View renders the model as a string.
func (m *Model) View() tea.View {
	if m.Done || (m.waiting && !m.Canceling) {
		return tea.NewView("")
	}
	if m.Canceling {
		return tea.NewView("Canceling…")
	}
	return tea.NewView(m.content(m.Height) + "\n")
}

// content renders the header and per-branch progress rows.
func (m *Model) content(height int) string {
	var b strings.Builder

	header := m.header()
	if header != "" {
		b.WriteString(header)
		b.WriteString("\n\n")
	}

	width := m.Width
	if width == 0 {
		width = defaultSubmitWidth
	}
	items := m.Items
	// Reserve the header, spacing and trailing newline. Keep the in-flight
	// branch visible and leave the complete list for the final summary.
	if height > 0 && len(items) > max(1, height-4-len(m.Warnings)) {
		count := max(1, height-4-len(m.Warnings))
		focus := len(items) - 1
		for i, item := range items {
			if item.Status == StatusSubmitting || item.Status == StatusSyncing {
				focus = i
				break
			}
			if item.Status == StatusPending && focus == len(items)-1 {
				focus = i
			}
		}
		start := min(max(0, focus-count/2), len(items)-count)
		items = items[start : start+count]
	}
	for i, item := range items {
		if m.Solo {
			b.WriteString(FormatSoloRow(item, m.spinner.View(), m.Styles))
		} else {
			b.WriteString(FormatCompactRow(item, width, m.spinner.View(), m.Styles))
		}
		if i < len(items)-1 {
			b.WriteString("\n")
		}
	}

	for _, warning := range m.Warnings {
		b.WriteString("\n")
		b.WriteString(warning)
	}

	return b.String()
}

// completionSummary is the verbose-mode output persisted to the terminal when
// the TUI exits. After a submission it lists every branch's final result
// (including failures); when nothing was submitted (dry run, all up to date) it
// falls back to the final plan view, which would otherwise be erased with the
// progress display. Warnings are appended in either case so they survive the
// screen clear. Compact mode builds its own summary in finalSummary and does
// not call this.
func (m *Model) completionSummary() string {
	var summary string
	if m.Solo {
		summary = FormatSoloSummary(m.Items)
		if failures := FormatFailureSummary(m.Items); failures != "" {
			if summary != "" {
				summary += "\n\n"
			}
			summary += failures
		}
	} else {
		summary = FormatFinalList(m.Items)
	}
	if summary == "" {
		return m.content(0)
	}
	if len(m.Warnings) > 0 {
		summary += "\n\n" + strings.Join(m.Warnings, "\n")
	}
	return summary
}

func (m *Model) header() string {
	if m.Activity != "" {
		return m.spinner.View() + " " + m.Activity
	}
	// A solo submit is framed by the plan line printed above the TUI; a count
	// header would just restate it.
	if m.Solo {
		return ""
	}
	count := len(m.Items)
	if count == 0 {
		return ""
	}
	noun := pluralPR(count)
	if m.Verbose {
		noun = pluralBranch(count)
	}
	title := fmt.Sprintf("Submitting %d %s", count, noun)
	if count > 1 {
		finished := 0
		for _, item := range m.Items {
			if item.Status == StatusDone || item.Status == StatusSyncing || item.Status == StatusError {
				finished++
			}
		}
		title += fmt.Sprintf("  %d/%d", finished, count)
	}
	return title
}

func pluralBranch(count int) string {
	if count == 1 {
		return "branch"
	}
	return "branches"
}
