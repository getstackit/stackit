package split

import (
	"charm.land/bubbles/v2/key"

	"github.com/getstackit/stackit/internal/tui/core"
)

// KeyMap defines key bindings for the split type picker
type KeyMap struct {
	Up     key.Binding
	Down   key.Binding
	Select key.Binding
	Cancel key.Binding
}

// ShortHelp returns key bindings for navigation help
func (k KeyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Select, k.Cancel}
}

// FullHelp returns all key bindings for full help display
func (k KeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{k.ShortHelp()}
}

// DefaultKeyMap contains the default key bindings for the split type picker
var DefaultKeyMap = KeyMap{
	Up: key.NewBinding(
		key.WithKeys(core.KeyUp, "k"),
		key.WithHelp("↑/k", "up"),
	),
	Down: key.NewBinding(
		key.WithKeys(core.KeyDown, "j"),
		key.WithHelp("↓/j", "down"),
	),
	Select: key.NewBinding(
		key.WithKeys(core.KeyEnter),
		key.WithHelp("enter", "select"),
	),
	Cancel: key.NewBinding(
		key.WithKeys(core.KeyCtrlC, core.KeyEsc),
		key.WithHelp("esc", "cancel"),
	),
}
