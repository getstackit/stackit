package handlers

import (
	"net/http"

	"github.com/getstackit/stackit/internal/actions/stackview"
	"github.com/getstackit/stackit/internal/api/registry"
	httpcontract "github.com/getstackit/stackit/internal/contracts/http"
	"github.com/getstackit/stackit/internal/engine"
)

// StacksHandler serves stack data.
type StacksHandler struct {
	reg *registry.Registry
}

// NewStacksHandler creates a handler that resolves the per-request repo
// from the registry.
func NewStacksHandler(reg *registry.Registry) *StacksHandler {
	return &StacksHandler{reg: reg}
}

// ServeHTTP handles GET stacks endpoints.
func (h *StacksHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	entry, ok := resolveRepo(h.reg, w, r)
	if !ok {
		return
	}

	ctx := r.Context()
	snapshot := entry.Engine.SnapshotForDisplay(ctx, engine.SortStrategySmart)
	root := r.PathValue("name")
	view, ok := stackview.ForStacks(snapshot, root)
	if !ok {
		http.Error(w, "stack not found", http.StatusNotFound)
		return
	}
	if root != "" {
		view = view.WithDetails(ctx, entry.Engine, entry.GitHub)
		writeJSON(w, httpcontract.MapStackDetail(view.Stacks()[0]))
		return
	}

	stacks := view.Stacks()
	summaries := make([]httpcontract.StackSummary, 0, len(stacks))
	for _, stack := range stacks {
		summaries = append(summaries, httpcontract.MapStackSummary(stack))
	}
	writeJSON(w, summaries)
}
