package branch

import (
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	"github.com/getstackit/stackit/internal/tui/style"
)

type lockPrompts struct{ out output.Output }

// PromptSubmitBeforeLock prompts user to submit unpushed changes before locking
func (h *lockPrompts) PromptSubmitBeforeLock() (bool, error) {
	return tui.PromptConfirm("Would you like to submit these changes before locking?", true)
}

// PromptUnlockDownstack prompts user to also unlock downstack locked branches
func (h *lockPrompts) PromptUnlockDownstack(lockedBranchNames []string) (bool, error) {
	var prompt string
	if len(lockedBranchNames) == 1 {
		prompt = fmt.Sprintf("Would you like to also unlock the downstack branch %s?", style.ColorBranchName(lockedBranchNames[0]))
	} else {
		prompt = fmt.Sprintf("Would you like to also unlock %d downstack branches (%s)?", len(lockedBranchNames), strings.Join(lockedBranchNames, ", "))
	}
	return tui.PromptConfirm(prompt, true)
}

// SubmitHandler returns a handler for the nested submit operation
func (h *lockPrompts) SubmitHandler() submit.Handler {
	return &lockSubmitHandler{splog: h.out}
}

// lockSubmitHandler implements submit.Handler for the nested submit operation within lock
type lockSubmitHandler struct {
	splog output.Output
}

func (h *lockSubmitHandler) OnEvent(e submit.Event) {
	if ev, ok := e.(submit.BranchProgressEvent); ok {
		switch ev.Status {
		case submit.StatusDone:
			h.splog.Info("  ✓ %s submitted → %s", ev.BranchName, ev.URL)
		case submit.StatusError:
			h.splog.Warn("  ✗ %s failed: %v", ev.BranchName, ev.Error)
		}
	}
}

func (h *lockSubmitHandler) Confirm(_ string, defaultYes bool) (bool, error) {
	return defaultYes, nil
}

func (h *lockSubmitHandler) IsInteractive() bool {
	return false
}
