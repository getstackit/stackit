package sync

import (
	"strings"
	"testing"

	"github.com/getstackit/stackit/internal/tui/core"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/tui"
	"github.com/getstackit/stackit/internal/tui/style"
)

func TestDetailMark_Glyph(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		mark DetailMark
		want string
	}{
		{"done shows ✓", MarkDone, style.GlyphSuccess},
		{"warn shows ⚠", MarkWarn, style.GlyphWarning},
		{"in progress shows →", MarkInProgress, style.GlyphProgress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// glyph() wraps the rune in color codes; assert the rune is present.
			require.Contains(t, tt.mark.glyph(), tt.want)
		})
	}
}

// viewString extracts the string content from a tea.View for test assertions.
func viewString(v tea.View) string {
	return v.Content
}

func TestNewModel(t *testing.T) {
	t.Parallel()
	model := NewModel()

	require.Equal(t, 0, model.TotalOps)
	require.Equal(t, 0, model.CompletedOps)
	require.False(t, model.Done)
	require.Equal(t, Phase(""), model.CurrentPhase)
}

func TestModel_Init(t *testing.T) {
	t.Parallel()
	model := NewModel()

	// Set up ready channel to capture signal
	readyChan := make(chan struct{})
	model.SetReadyChan(readyChan)

	cmd := model.Init()

	// Should signal ready
	select {
	case <-readyChan:
		// Ready signal received as expected
	default:
		t.Error("expected ready signal but channel was not closed")
	}

	// Should return a spinner tick command
	require.NotNil(t, cmd, "Init should return a command for spinner tick")
}

func TestModel_Update_PhaseStartMsg(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Start trunk phase - the header is deferred (committed lazily on the first
	// detail), so no command is returned yet.
	newModel, cmd := model.Update(PhaseStartMsg{Phase: PhaseTrunk, Message: "📥 Pulling from remote..."})
	m := newModel.(*Model)

	require.Equal(t, PhaseTrunk, m.CurrentPhase)
	require.Empty(t, m.CurrentDetail) // Detail cleared on phase start
	require.Nil(t, cmd, "phase start should defer its header until the first detail")
	require.False(t, m.headers.Committed(PhaseTrunk), "header should not be committed before any detail")
}

func TestModel_Update_EmptyPhaseSuppressed(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// A phase that starts but never emits a detail must not commit a header.
	newModel, _ := model.Update(PhaseStartMsg{Phase: PhaseBranches, Message: "📥 Syncing stack branches..."})
	m := newModel.(*Model)
	newModel, _ = m.Update(PhaseStartMsg{Phase: PhaseClean, Message: "🧹 Cleaning branches..."})
	m = newModel.(*Model)

	require.False(t, m.headers.Committed(PhaseBranches), "empty branches phase should not commit a header")
	require.False(t, m.headers.Committed(PhaseClean), "empty clean phase should not commit a header")
	require.False(t, m.headers.Any(), "no headers should have been committed")
}

func TestModel_Update_PhaseTransition(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Start trunk phase
	newModel, _ := model.Update(PhaseStartMsg{Phase: PhaseTrunk, Message: "📥 Pulling..."})
	m := newModel.(*Model)

	// Start github phase
	newModel, _ = m.Update(PhaseStartMsg{Phase: PhaseGitHub, Message: "🔄 Fetching..."})
	m = newModel.(*Model)

	require.Equal(t, PhaseGitHub, m.CurrentPhase)
}

func TestModel_Update_PhaseDetailMsg(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Start trunk phase first
	newModel, _ := model.Update(PhaseStartMsg{Phase: PhaseTrunk, Message: "📥 Pulling..."})
	m := newModel.(*Model)

	// Add a detail to trunk phase - returns a tea.Printf command
	newModel, cmd := m.Update(PhaseDetailMsg{
		Phase:   PhaseTrunk,
		Message: "main fast-forwarded to abc1234",
	})
	m = newModel.(*Model)

	require.Empty(t, m.CurrentDetail)
	require.NotNil(t, cmd, "should return print command")
	require.True(t, m.headers.Committed(PhaseTrunk), "first detail should commit the phase header")
}

func TestModel_Update_PhaseDetailMsg_WithWarn(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Add a detail with warning mark
	newModel, cmd := model.Update(PhaseDetailMsg{
		Phase:   PhaseTrunk,
		Message: "branch diverged",
		Mark:    MarkWarn,
	})
	m := newModel.(*Model)

	require.Empty(t, m.CurrentDetail)
	require.NotNil(t, cmd, "should return print command")
}

func TestModel_Update_ProgressTickMsg(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Update progress
	newModel, cmd := model.Update(ProgressTickMsg{
		Completed: 5,
		Total:     10,
	})
	m := newModel.(*Model)

	require.Equal(t, 5, m.CompletedOps)
	require.Equal(t, 10, m.TotalOps)
	require.Nil(t, cmd)
}

func TestModel_Update_CompleteMsg(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Send complete message
	newModel, cmd := model.Update(CompleteMsg{
		Summary: "All done!",
	})
	m := newModel.(*Model)

	require.True(t, m.Done)
	require.Equal(t, "All done!", m.Summary)

	// Should return the summary print; quit follows once it has drained
	require.NotNil(t, cmd)
}

func TestModel_Update_KeyMsg_Quit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		msg  tea.Msg
	}{
		{"ctrl+c quits", tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}},
		{"q quits", tea.KeyPressMsg{Code: 'q', Text: "q"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := NewModel()
			model.Init()

			_, cmd := model.Update(tt.msg)

			require.NotNil(t, cmd, "should return quit command")
		})
	}
}

func TestModel_Update_WindowSizeMsg(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	newModel, _ := model.Update(tea.WindowSizeMsg{Width: 100, Height: 50})
	m := newModel.(*Model)

	require.Equal(t, 100, m.Width)
	require.Equal(t, 50, m.Height)
	require.LessOrEqual(t, lipgloss.Width(m.View().Content), 100)
}

func TestModel_Update_WindowSizeMsg_NarrowTerminal(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	newModel, _ := model.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	m := newModel.(*Model)

	require.Equal(t, 50, m.Width)
	require.Equal(t, 30, m.Height)
	require.LessOrEqual(t, lipgloss.Width(m.View().Content), 50)
}

func TestModel_View_InProgress(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()
	model.Update(core.ShowProgressMsg{})

	// Start a phase
	newModel, _ := model.Update(PhaseStartMsg{Phase: PhaseTrunk, Message: "📥 Pulling..."})
	m := newModel.(*Model)

	// Update progress
	newModel, _ = m.Update(ProgressTickMsg{Completed: 3, Total: 10})
	m = newModel.(*Model)

	view := viewString(m.View())

	// Should contain progress info (package-manager style single line)
	require.Contains(t, view, "3/10")
	// Should contain spinner
	require.NotEmpty(t, view)
}

func TestModel_View_Completed(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Complete the operation
	newModel, _ := model.Update(CompleteMsg{Summary: "Everything synced!"})
	m := newModel.(*Model)

	view := viewString(m.View())

	// View should be empty when done (summary printed via tea.Printf)
	require.Empty(t, view)
}

func TestModel_Update_SpinnerTickMsg(t *testing.T) {
	t.Parallel()
	model := NewModel()
	model.Init()

	// Send a spinner tick
	_, cmd := model.Update(spinner.TickMsg{})

	// Should return another tick command to keep spinner animating
	require.NotNil(t, cmd, "should return spinner tick command")
}

// TestMessageRecorder_Usage demonstrates how MessageRecorder can be used
// to test message flow in more complex scenarios
func TestMessageRecorder_Usage(t *testing.T) {
	t.Parallel()
	recorder := tui.NewMessageRecorder()

	// Record some messages
	recorder.Record(PhaseStartMsg{Phase: PhaseTrunk, Message: "📥 Pulling..."})
	recorder.Record(PhaseDetailMsg{Phase: PhaseTrunk, Message: "test"})
	recorder.Record(ProgressTickMsg{Completed: 1, Total: 5})

	require.Equal(t, 3, recorder.Count())

	// Check for specific message types
	hasPhaseStart := recorder.HasMessage(func(msg tea.Msg) bool {
		_, ok := msg.(PhaseStartMsg)
		return ok
	})
	require.True(t, hasPhaseStart)

	hasComplete := recorder.HasMessage(func(msg tea.Msg) bool {
		_, ok := msg.(CompleteMsg)
		return ok
	})
	require.False(t, hasComplete)

	// Reset and verify
	recorder.Reset()
	require.Equal(t, 0, recorder.Count())
}

func TestModel_GetStatusText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		phase    Phase
		expected string
	}{
		{"trunk", PhaseTrunk, "Pulling from remote..."},
		{"branches", PhaseBranches, "Syncing branches..."},
		{"github", PhaseGitHub, "Fetching remote branches and PR status..."},
		{"clean", PhaseClean, "Cleaning branches..."},
		{"restack", PhaseRestack, "Restacking branches..."},
		{"unknown", Phase(""), "Syncing..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := NewModel()
			model.CurrentPhase = tt.phase
			text := model.getStatusText()
			require.Equal(t, tt.expected, text)
		})
	}
}

func TestLiveActivityFitsTerminal(t *testing.T) {
	t.Parallel()
	for _, width := range []int{1, 20, 40, 80, 120} {
		m := NewModel()
		m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		_, cmd := m.Update(PhaseDetailMsg{Phase: PhaseGitHub, Mark: MarkInProgress, Message: "Checking PR for " + strings.Repeat("branch", 30)})
		require.Nil(t, cmd, "in-flight activity must not print to scrollback")
		require.LessOrEqual(t, lipgloss.Width(m.View().Content), width)
		require.NotContains(t, m.View().Content, "0/0")
	}
	m := NewModel()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(PhaseStartMsg{Phase: PhaseGitHub})
	require.Contains(t, ansi.Strip(m.View().Content), "Fetching remote branches and PR status...")
}

func TestConcurrentRebaseActivity(t *testing.T) {
	t.Parallel()
	m := NewModel()
	m.Update(PhaseStartMsg{Phase: PhaseRestack})
	m.Update(ActivityMsg{Branch: "feat/api", Parent: "main"})
	m.Update(ActivityMsg{Branch: "feat/web", Parent: "main"})
	require.Contains(t, m.getStatusText(), "feat/api onto main (+1 active)")
	m.Update(ActivityMsg{Branch: "feat/api", Finished: true})
	require.Contains(t, m.getStatusText(), "feat/web onto main")
	require.NotContains(t, m.getStatusText(), "feat/api")
	m.Update(ActivityMsg{Branch: "feat/web", Finished: true})
	require.Equal(t, "Restacking branches...", m.getStatusText())
	require.Zero(t, m.CompletedOps, "validation does not mark branch refs as updated")
}

func TestProgressDelayKeepsCancellationVisible(t *testing.T) {
	t.Parallel()
	m := NewModel()
	require.NotNil(t, m.Init())
	require.Empty(t, m.View().Content)
	m.Canceling = true
	require.Contains(t, m.View().Content, "Canceling")
	m.Canceling = false
	m.Update(core.ShowProgressMsg{})
	require.NotEmpty(t, m.View().Content)
}
