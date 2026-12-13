package handlers

import (
	"net/http"

	"github.com/getstackit/stackit/internal/actions/stackview"
	"github.com/getstackit/stackit/internal/api/registry"
	httpcontract "github.com/getstackit/stackit/internal/contracts/http"
	"github.com/getstackit/stackit/internal/engine"
)

// BranchesHandler serves branch data.
type BranchesHandler struct {
	reg *registry.Registry
}

// NewBranchesHandler creates a handler that resolves the per-request repo
// from the registry.
func NewBranchesHandler(reg *registry.Registry) *BranchesHandler {
	return &BranchesHandler{reg: reg}
}

// ServeHTTP handles GET branches endpoints.
func (h *BranchesHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	entry, ok := resolveRepo(h.reg, w, r)
	if !ok {
		return
	}

	branchName := r.PathValue("name")
	if branchName != "" && !validateBranchName(w, branchName) {
		return
	}
	ctx := r.Context()
	snapshot := entry.Engine.SnapshotForDisplay(ctx, engine.SortStrategyAlphabetical)
	view, ok := stackview.ForBranches(snapshot, branchName)
	if !ok {
		http.Error(w, "branch not found or not tracked", http.StatusNotFound)
		return
	}
	branches := view.WithDetails(ctx, entry.Engine, entry.GitHub).Branches()
	if branchName != "" {
		writeJSON(w, httpcontract.MapBranch(branches[0]))
		return
	}
	responses := make([]httpcontract.BranchResponse, 0, len(branches))
	for _, branch := range branches {
		responses = append(responses, httpcontract.MapBranch(branch))
	}
	writeJSON(w, responses)
}
