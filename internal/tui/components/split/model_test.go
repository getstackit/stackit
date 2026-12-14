package split

import (
	"testing"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

func TestModel_Update_KeyMsg_Quit_MarksCanceled(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		msg  tea.Msg
	}{
		{"ctrl+c cancels", tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}},
		{"escape cancels", tea.KeyPressMsg{Code: tea.KeyEsc}},
		{"q cancels", tea.KeyPressMsg{Code: 'q', Text: "q"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := NewModel([]TypeChoice{{Style: StyleHunk, Available: true}})
			model.Init()

			newModel, cmd := model.Update(tt.msg)
			m := newModel.(*Model)

			require.NotNil(t, cmd, "should return quit command")
			require.True(t, m.Result().Canceled, "result should be marked canceled")
			require.True(t, m.Done)
		})
	}
}

func TestModel_Update_SpinnerTickMsg_DoesNotCancel(t *testing.T) {
	t.Parallel()
	model := NewModel([]TypeChoice{{Style: StyleHunk, Available: true}})
	model.Init()

	newModel, cmd := model.Update(spinner.TickMsg{})
	m := newModel.(*Model)

	require.NotNil(t, cmd, "should return spinner tick command")
	require.False(t, m.Result().Canceled, "spinner tick should not cancel the picker")
	require.False(t, m.Done)
}

func TestTypePickerSkipsUnavailableChoices(t *testing.T) {
	t.Parallel()
	m := NewModel([]TypeChoice{
		{Style: StyleHunk, Available: true},
		{Style: StyleCommit, Available: false},
		{Style: StyleFile, Available: true},
	})
	m.Init()
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.NotNil(t, cmd)
	require.Equal(t, Result{Style: StyleFile}, m.Result())
	require.Empty(t, m.View().Content)
}
