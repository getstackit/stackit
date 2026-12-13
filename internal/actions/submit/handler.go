package submit

// Handler receives events from the submit action and handles user interaction.
// Implementations should handle events appropriately for their UI context
// (interactive terminal, non-interactive, dashboard, etc.)
type Handler interface {
	// Run and Action deliver events synchronously, one at a time per
	// submission. Parallel branches can finish in any order. Return before
	// waiting for another event from the same submission.
	// Handlers should use type switches to handle specific event types.
	OnEvent(event Event)

	// Confirm prompts for user confirmation when the --confirm flag is used.
	// Returns (confirmed, error).
	// Non-interactive handlers should return (defaultYes, nil).
	Confirm(message string, defaultYes bool) (bool, error)

	// IsInteractive returns true if the handler supports interactive prompts.
	// Used to determine whether to prompt for actions like tracking untracked branches.
	IsInteractive() bool
}

// silentHandler supplies non-interactive defaults for result-only callers.
type silentHandler struct{}

func (silentHandler) OnEvent(Event)                                   {}
func (silentHandler) Confirm(_ string, defaultYes bool) (bool, error) { return defaultYes, nil }
func (silentHandler) IsInteractive() bool                             { return false }
