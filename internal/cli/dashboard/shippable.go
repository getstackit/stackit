// Package dashboard provides the interactive shippable work TUI.
package dashboard

import (
	"errors"
	"os"

	"github.com/getstackit/stackit/internal/term"

	tea "charm.land/bubbletea/v2"

	"github.com/getstackit/stackit/internal/app"
)

// RunShippable starts the shippable work dashboard.
func RunShippable(ctx *app.Context, opts ShippableOptions) error {
	if !term.IsInteractive() {
		return errors.New("dashboard requires an interactive terminal")
	}

	m := newShippableModel(ctx, ctx.Config, opts)

	// Note: The dashboard uses alt-screen mode which is not directly supported
	// by tui.Runner. We use tea.NewProgram directly with appropriate options.
	// The model embeds core.BaseModel for ready signaling and common handling.
	p := tea.NewProgram(m, tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout))
	_, err := p.Run()
	return err
}
