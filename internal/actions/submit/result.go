package submit

import (
	"net/url"
	"path"
	"strconv"
	"sync"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// Result records a submit run in plan order, including partial success.
// Its JSON representation is the stable submit --json contract.
type Result struct {
	Outcome  CompletionOutcome `json:"outcome"`
	Message  string            `json:"message,omitempty"`
	Error    string            `json:"error,omitempty"`
	Branches []BranchResult    `json:"branches"`
	// GitHubStacks contains every native GitHub Stack reconciled during submit.
	GitHubStacks []GitHubStackResult `json:"github_stacks,omitempty"`
	// GitHubStackSkips contains every reason configured native Stack sync skipped
	// an otherwise submitted component.
	GitHubStackSkips []string `json:"github_stack_skips,omitempty"`
	// GitHubStack is retained for backwards compatibility when exactly one
	// native Stack was reconciled. Use GitHubStacks for new consumers.
	GitHubStack *GitHubStackResult `json:"github_stack,omitempty"`
	// GitHubStackSkipped is retained for backwards compatibility when exactly
	// one component was skipped. Use GitHubStackSkips for new consumers.
	GitHubStackSkipped string `json:"github_stack_skipped,omitempty"`
}

// GitHubStackResult identifies native GitHub Stack metadata reconciled by submit.
type GitHubStackResult struct {
	Number       github.StackNumber `json:"number"`
	PullRequests []git.PRNumber     `json:"pull_requests"`
	Action       string             `json:"action"`
}

// BranchResult is one branch's plan and final PR write outcome.
type BranchResult struct {
	Branch      string            `json:"branch"`
	Action      string            `json:"action,omitempty"` // "create" or "update"
	Status      string            `json:"status"`           // pending, done, error, skipped
	PR          *git.PRNumber     `json:"pr,omitempty"`
	URL         string            `json:"url,omitempty"`
	SkipReason  string            `json:"skip_reason,omitempty"`
	Error       string            `json:"error,omitempty"`
	Warnings    []string          `json:"warnings,omitempty"`
	Regenerated *PRContentPreview `json:"regenerated,omitempty"`
}

// Submitted returns only PR writes that landed, in plan order.
func (r Result) Submitted() []string {
	var names []string
	for _, b := range r.Branches {
		if b.Status == string(StatusDone) {
			names = append(names, b.Branch)
		}
	}
	return names
}

func (r Result) Success() bool {
	return r.Outcome != "" && r.Error == "" && (CompletionEvent{Outcome: r.Outcome}).Success()
}

// submission owns the result. The optional UI observes progress, but cannot
// change whether a PR write succeeded or which pending markers are cleared.
type submission struct {
	Handler
	mu         sync.Mutex
	observerMu sync.Mutex
	result     Result
	index      map[string]int
}

func newSubmission(observer Handler) *submission {
	if observer == nil {
		observer = silentHandler{}
	}
	return &submission{Handler: observer, result: Result{Branches: []BranchResult{}}, index: make(map[string]int)}
}

// Serialize callbacks per run. Keep the result lock independent so a slow
// UI cannot block other workers from recording a completed PR write.
func (h *submission) notify(event Event) {
	h.observerMu.Lock()
	defer h.observerMu.Unlock()
	h.Handler.OnEvent(event)
}

func (h *submission) complete(e CompletionEvent) {
	h.result.Outcome = e.Outcome
	h.result.Message = e.Message
	h.notify(e)
}

// Only the worker that performed the PR write can finalize a branch.
// Footer progress can never turn a skipped branch into a submitted one.
func (h *submission) finishBranch(name, url string, err error) {
	h.mu.Lock()
	b := h.branch(name)
	status := StatusDone
	if err != nil {
		status = StatusError
		b.Error = err.Error()
	}
	b.Status = string(status)
	b.URL = url
	if b.PR == nil && url != "" {
		b.PR = prNumberFromPullURL(url)
	}
	h.mu.Unlock()
	h.notify(BranchProgressEvent{BranchName: name, Status: status, URL: url, Error: err})
}

// Record plan details and warnings synchronously before forwarding them.
// Never hold the result lock across an adapter callback.
func (h *submission) OnEvent(e Event) {
	h.mu.Lock()
	switch ev := e.(type) {
	case BranchPlanEvent:
		b := h.branch(ev.BranchName)
		b.Regenerated = ev.Regenerated
		b.Action = string(ev.Action)
		b.PR = ev.PRNumber
		if ev.Skipped {
			b.Status = string(StatusSkipped)
			b.SkipReason = ev.SkipReason
		} else {
			b.Status = string(StatusPending)
		}

	case BranchWarningEvent:
		b := h.branch(ev.BranchName)
		b.Warnings = append(b.Warnings, ev.Warning)

	case GitHubStackSyncedEvent:
		stack := GitHubStackResult{Number: ev.Number, PullRequests: ev.PullRequests, Action: string(ev.Action)}
		h.result.GitHubStacks = append(h.result.GitHubStacks, stack)
		if len(h.result.GitHubStacks) == 1 {
			h.result.GitHubStack = &h.result.GitHubStacks[0]
		} else {
			h.result.GitHubStack = nil
		}

	case GitHubStackSkippedEvent:
		h.result.GitHubStackSkips = append(h.result.GitHubStackSkips, ev.Reason)
		if len(h.result.GitHubStackSkips) == 1 {
			h.result.GitHubStackSkipped = ev.Reason
		} else {
			h.result.GitHubStackSkipped = ""
		}
	}
	h.mu.Unlock()
	h.notify(e)
}

// branch returns the result entry for name, creating it on first sight so
// event order never drops data.
func (h *submission) branch(name string) *BranchResult {
	if i, ok := h.index[name]; ok {
		return &h.result.Branches[i]
	}
	h.index[name] = len(h.result.Branches)
	h.result.Branches = append(h.result.Branches, BranchResult{Branch: name})
	return &h.result.Branches[len(h.result.Branches)-1]
}

// prNumberFromPullURL extracts the PR number from a GitHub pull URL.
func prNumberFromPullURL(raw string) *git.PRNumber {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	n, err := strconv.Atoi(path.Base(u.Path))
	if err != nil {
		return nil
	}
	return new(git.PRNumber(n))
}
