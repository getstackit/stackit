package handlers

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/getstackit/stackit/internal/app/actiondeps"

	"github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/api/auth"
	"github.com/getstackit/stackit/internal/api/registry"
	"github.com/getstackit/stackit/internal/api/reqid"
	"github.com/getstackit/stackit/internal/app"
	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/output"
)

// SubmitHandler handles POST requests to submit a stack.
type SubmitHandler struct {
	reg *registry.Registry
}

// NewSubmitHandler creates a handler that resolves the per-request repo
// from the registry.
func NewSubmitHandler(reg *registry.Registry) *SubmitHandler {
	return &SubmitHandler{reg: reg}
}

type submitResponse struct {
	Success          bool                     `json:"success"`
	Message          string                   `json:"message"`
	Outcome          submit.CompletionOutcome `json:"outcome"`
	GitHubStackSkips []string                 `json:"githubStackSkips,omitempty"`
	Branches         []branchResult           `json:"branches,omitempty"`
}

type branchResult struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	URL        string   `json:"url,omitempty"`
	Error      string   `json:"error,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
	SkipReason string   `json:"skipReason,omitempty"`
}

// ServeHTTP handles the submit request.
func (h *SubmitHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	entry, ok := resolveRepo(h.reg, w, r)
	if !ok {
		return
	}

	rootBranch := r.PathValue("rootBranch")
	if rootBranch == "" {
		http.NotFound(w, r)
		return
	}
	if !validateBranchName(w, rootBranch) {
		return
	}

	// Audit line for a mutating call. "actor" is whichever GitHub login
	// the session belongs to; unauthenticated submits (only possible
	// when -auth-disabled is set on a private deploy) log actor=<none>.
	actor := "<none>"
	if sess := auth.SessionFromContext(r.Context()); sess != nil {
		actor = sess.GitHubLogin
	}
	slog.Info("audit", "action", "submit", "actor", actor, "repo", entry.ID, "branch", rootBranch, "request_id", reqid.FromContext(r.Context())) //nolint:gosec // values emitted as structured slog fields

	ctx := app.NewContext(entry.Engine,
		app.WithRepoRoot(entry.RepoRoot),
		app.WithInteractive(false),
		app.WithWriter(io.Discard),
		app.WithLogger(output.NewNullLogger()),
		app.WithGitHubRunner(entry.GHRunner),
	)
	ctx.Context = r.Context()
	ctx.GitHubClient = entry.GitHub
	cfg, err := config.LoadConfig(entry.RepoRoot)
	if err != nil {
		http.Error(w, "failed to load repository configuration", http.StatusInternalServerError)
		return
	}
	ctx.Config = cfg
	deps := submit.Deps{
		Engine:      ctx.Engine,
		Out:         ctx.Output,
		Log:         ctx.Logger,
		GitHub:      ctx.GitHub,
		GitHubError: ctx.GitHubError,
		GHRunner:    ctx.GHRunner,
		PRSync:      actiondeps.PRSync(ctx),
		Restack:     actiondeps.Restack(ctx),
		Snapshots:   actiondeps.Snapshots(ctx),
		Prompts:     ctx.Prompts(),
		Verify:      ctx.Verify,
		Config:      cfg,
	}

	opts := submit.Options{
		Branch:     rootBranch,
		Restack:    true,
		StackRange: engine.StackRangeUpstack(engine.IncludeCurrentBranch),
	}

	result, err := submit.Run(ctx.Context, deps, opts, nil)
	response := submitResponseFrom(result)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
	}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		slog.Warn("writing submit response", "error", err)
	}
}

func submitResponseFrom(result submit.Result) submitResponse {
	response := submitResponse{
		Success: result.Success(), Message: result.Message,
		Outcome: result.Outcome, GitHubStackSkips: result.GitHubStackSkips,
	}
	if result.Error != "" {
		response.Message = result.Error
	}
	for _, b := range result.Branches {
		response.Branches = append(response.Branches, branchResult{
			Name: b.Branch, Status: b.Status, URL: b.URL,
			Error: b.Error, Warnings: b.Warnings, SkipReason: b.SkipReason,
		})
	}
	return response
}
