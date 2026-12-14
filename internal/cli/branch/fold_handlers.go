package branch

import (
	"github.com/getstackit/stackit/internal/actions/fold"
	"github.com/getstackit/stackit/internal/actions/handler"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui/style"
)

// SimpleFoldHandler provides streaming text output for fold operations
type SimpleFoldHandler struct {
	common.BaseHandler
	currentBranch string
	parentBranch  string
}

// NewSimpleFoldHandler creates a new SimpleFoldHandler
func NewSimpleFoldHandler(out output.Output) *SimpleFoldHandler {
	return &SimpleFoldHandler{
		BaseHandler: common.NewBaseHandler(out),
	}
}

// Start is called at the beginning of fold
func (h *SimpleFoldHandler) Start(currentBranch, parentBranch string, _ bool) {
	h.Lock()
	defer h.Unlock()
	h.currentBranch = currentBranch
	h.parentBranch = parentBranch
}

// OnStep is called for each step in the fold process
func (h *SimpleFoldHandler) OnStep(_ fold.Step, _ handler.StepStatus, _ string) {
	// Steps are handled silently in simple handler
}

// Complete is called when fold finishes
func (h *SimpleFoldHandler) Complete(result fold.Result) {
	h.Lock()
	defer h.Unlock()

	h.Output.Info("Folded %s into %s",
		style.ColorBranchName(result.FoldedBranch),
		style.ColorCurrentBranch(result.IntoBranch))
}
