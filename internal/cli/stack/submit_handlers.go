package stack

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/getstackit/stackit/internal/term"

	"charm.land/lipgloss/v2"

	"github.com/getstackit/stackit/internal/actions"
	"github.com/getstackit/stackit/internal/actions/submit"
	"github.com/getstackit/stackit/internal/cli/common"
	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui"
	submitComponent "github.com/getstackit/stackit/internal/tui/components/submit"
	"github.com/getstackit/stackit/internal/tui/core"
	"github.com/getstackit/stackit/internal/tui/style"
)

// SubmitVerbosity selects how much per-branch detail the submit handlers emit.
type SubmitVerbosity int

const (
	// SubmitCompact prints an outcome-focused summary (the default UX).
	SubmitCompact SubmitVerbosity = iota
	// SubmitVerbose retains the full branch-by-branch plan and result list.
	SubmitVerbose
)

func (v SubmitVerbosity) verbose() bool { return v == SubmitVerbose }

// nameStyle selects how pad renders a branch name.
type nameStyle int

const (
	// nameStylePlain renders the name in the normal branch-name color.
	nameStylePlain nameStyle = iota
	// nameStyleDim renders the name dimmed, for skipped branches.
	nameStyleDim
)

// NewSubmitUI creates the handler for submit operations and the stop function
// that releases everything it holds: the pending preparation notice and the
// terminal runner. Caller must defer stop() so every exit path, including
// validation errors, cancels the notice and restores the terminal.
func NewSubmitUI(out output.Output, logger output.Logger, verbosity SubmitVerbosity) (submit.Handler, func()) {
	_, handler, stop := newSubmitUI(out, logger, verbosity, nil)
	return handler, stop
}

func newSubmitUI(out output.Output, logger output.Logger, verbosity SubmitVerbosity, cancel func()) (*tui.Runner, submit.Handler, func()) {
	if term.IsInteractive() {
		model := submitComponent.NewModel(nil)
		model.Verbose = verbosity.verbose()
		model.OnCancel = cancel
		runner := tui.NewRunner(model, out, logger)
		// Start lazily when the submission phase begins rather than here: the
		// stack and plan print as plain lines, so a submit that turns out to
		// have nothing to do never flashes the bubbletea startup/teardown
		// sequence. See InteractiveSubmitHandler.OnEvent.
		handler := NewInteractiveSubmitHandler(runner, model, out, verbosity)
		return runner, handler, func() {
			handler.StopPreparationNotice()
			runner.Cleanup()
		}
	}
	return nil, NewSimpleSubmitHandler(out, verbosity), func() {}
}

// preparationNoticeDelay keeps quick submits silent: the "checking remote"
// notice only prints when preparation outlasts it.
const preparationNoticeDelay = core.ProgressDelay

// maxNamedSkipGroup is the largest skipped-branch group that still lists its
// branch names when there is active work; bigger groups show only the count.
const maxNamedSkipGroup = 3

// planPrinter prints the stack and per-branch plan as a single merged list,
// shared by both submit handlers. It adapts its framing to the shape of the
// work: a lone branch off trunk reads as a single PR, while a real stack keeps
// the stack header and aligned columns.
type planPrinter struct {
	out           output.Output
	verbose       bool
	fullNames     bool // print full branch names (piped output) instead of short ones
	names         *style.BranchNameResolver
	scopes        map[string]string
	worktrees     map[string]engine.WorktreePath
	parents       map[string]string
	current       string
	trunk         string
	solo          bool // exactly one submittable branch — drop the stack framing
	nameWidth     int  // widest decorated branch name, for column alignment
	events        []submit.BranchPlanEvent
	explainedSkip bool
	printed       bool
}

// SetStack stashes the stack annotations so plan lines can include them, and
// derives the framing (solo vs stack) and column width from the full branch set
// — both are known before the first plan line streams in.
func (p *planPrinter) SetStack(stack submit.StackSnapshot) {
	p.scopes = stack.ScopeMap
	p.worktrees = stack.WorktreeMap
	p.parents = stack.ParentMap
	p.current = stack.CurrentBranch
	p.trunk = stack.TrunkBranch
	p.solo = len(stack.Branches) == 1
	p.events = p.events[:0]
	p.printed = false
	p.explainedSkip = false
	p.nameWidth = 0
	p.names = style.NewBranchNameResolver(stack.Branches...)
	p.names.Observe(stack.TrunkBranch)
	for _, base := range p.parents {
		p.names.Observe(base)
	}

	for _, name := range stack.Branches {
		if w := lipgloss.Width(p.decoratedName(name)); w > p.nameWidth {
			p.nameWidth = w
		}
	}
}

// name renders a branch name. Piped output keeps the full name so scripts and
// agents can pass it back to `stackit checkout`; terminals get the short form
// unless another branch in the stack shares it.
func (p *planPrinter) name(branchName string) string {
	if p.fullNames {
		return branchName
	}
	if p.names == nil {
		p.names = style.NewBranchNameResolver()
	}
	return p.names.Short(branchName)
}

// decoratedName is the display name plus scope and worktree annotations.
func (p *planPrinter) decoratedName(branchName string) string {
	name := p.name(branchName)
	if scope := p.scopes[branchName]; scope != "" {
		name += " [" + scope + "]"
	}
	if p.worktrees[branchName] != "" {
		name += " 📂 worktree"
	}
	return name
}

// AddLine records one branch of the plan. The plan renders once all rows are
// known so skipped branches can be grouped instead of repeating the same reason
// on every line.
func (p *planPrinter) AddLine(ev submit.BranchPlanEvent) {
	if ev.IsCurrent {
		p.current = ev.BranchName
	}
	if p.names != nil {
		p.names.Observe(ev.Base, ev.PreviousBase)
	}
	p.events = append(p.events, ev)
}

// Flush renders the buffered submit plan.
func (p *planPrinter) Flush() {
	if p.printed || len(p.events) == 0 {
		return
	}
	p.printed = true
	if !p.verbose {
		if summary := p.compactSummary(); summary != "" {
			p.out.Info("● %s", summary)
		}
		p.printCompactExceptions()
		return
	}

	if p.solo {
		p.printSoloLine(p.events[0])
		return
	}

	header := style.ColorMagenta("Submit plan")
	if p.trunk != "" {
		header += " → " + style.ColorBranchNameWithTrunk(p.trunk, style.BranchStyleOpts{IsTrunk: true})
	}
	p.out.Info("%s", header)

	active, skipped := p.partition()
	if len(active) > 0 {
		p.out.Info("%s", sectionHeader("Will submit", len(active), false))
		for _, ev := range active {
			p.printActiveLine(ev)
		}
	}
	for _, group := range skipped {
		p.out.Info("%s", sectionHeader(skipGroupTitle(group.reason), len(group.events), true))
		// Small groups list their names so "why didn't my branch go out?" is
		// answerable at a glance; only large groups collapse to a bare count.
		if len(active) > 0 && len(group.events) > maxNamedSkipGroup {
			continue
		}
		for _, ev := range group.events {
			p.printSkippedName(ev)
		}
	}
}

// printCompactExceptions keeps the plan rows a compact run must not hide: one
// line per unexpected skip reason, and active branches with no commits.
// Unchanged branches are the expected default and stay silent.
func (p *planPrinter) printCompactExceptions() {
	active, skipped := p.partition()
	for _, group := range skipped {
		if group.reason == engine.ReasonNoChanges || group.reason == "" {
			continue
		}
		p.explainedSkip = true
		p.out.Info("  ○ %s skipped: %s", p.nameList(group.events), group.reason)
	}
	for _, ev := range active {
		// Planning only marks submittable branches as empty.
		if ev.Empty {
			p.out.Info("  ○ %s has no commits", p.name(ev.BranchName))
		}
	}
}

// nameList joins up to maxNamedSkipGroup branch names, summarizing the rest
// as a count so a large group stays on one short line.
func (p *planPrinter) nameList(events []submit.BranchPlanEvent) string {
	shown := min(len(events), maxNamedSkipGroup)
	names := make([]string, shown)
	for i, ev := range events[:shown] {
		names[i] = p.name(ev.BranchName)
	}
	list := strings.Join(names, ", ")
	if rest := len(events) - shown; rest > 0 {
		list += fmt.Sprintf(" and %d more", rest)
	}
	return list
}

// compactSummary describes only the work that submit will perform. The
// default submit output is an action summary, not a stack visualization; the
// full branch-by-branch plan is available with --verbose.
func (p *planPrinter) compactSummary() string {
	var creates, updates int
	for _, ev := range p.events {
		if ev.Skipped {
			continue
		}
		switch ev.Action {
		case engine.SubmitActionCreate:
			creates++
		case engine.SubmitActionUpdate:
			updates++
		}
	}

	parts := make([]string, 0, 2)
	if creates > 0 {
		parts = append(parts, fmt.Sprintf("open %d %s", creates, actions.Pluralize("PR", creates)))
	}
	if updates > 0 {
		parts = append(parts, fmt.Sprintf("update %d %s", updates, actions.Pluralize("PR", updates)))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Will " + strings.Join(parts, " · ")
}

func (p *planPrinter) printActiveLine(ev submit.BranchPlanEvent) {
	marker := "  "
	if ev.IsCurrent {
		marker = "● "
	}
	name := p.pad(p.decoratedName(ev.BranchName), nameStylePlain, ev.IsCurrent)

	action := string(ev.Action)
	if ev.PRNumber != nil {
		action = fmt.Sprintf("%s %s", action, style.ColorYellow(fmt.Sprintf("#%d", *ev.PRNumber)))
	}
	line := fmt.Sprintf("%s%s → %s  %s", marker, name, p.planBase(ev), colorAction(ev.Action, action))
	line += p.planDetails(ev)
	if ev.Empty {
		line += " " + style.ColorDim("(empty)")
	}
	p.out.Info("%s", line)
	p.printRegenerated(ev)
}

func (p *planPrinter) printSkippedName(ev submit.BranchPlanEvent) {
	marker := "  "
	if ev.IsCurrent {
		marker = style.ColorGreen("● ")
	}
	name := p.pad(p.decoratedName(ev.BranchName), nameStyleDim, ev.IsCurrent)
	if ev.PRNumber != nil {
		name += style.ColorDim(fmt.Sprintf("  #%d", *ev.PRNumber))
	}
	p.out.Info("%s%s", marker, name)
}

// printSoloLine renders the plan for a single branch as "name → base action",
// without the stack header — there is no stack to frame.
func (p *planPrinter) printSoloLine(ev submit.BranchPlanEvent) {
	name := p.decoratedName(ev.BranchName)
	base := p.planBase(ev)

	if ev.Skipped {
		p.out.Info("%s → %s %s",
			style.ColorBranchNamePlain(name, style.BranchStyleOpts{IsCurrent: ev.IsCurrent}),
			style.ColorBranchNameWithTrunk(base, style.BranchStyleOpts{IsTrunk: base == p.trunk}),
			style.ColorDim("— "+ev.SkipReason))
		return
	}

	action := string(ev.Action)
	if ev.PRNumber != nil {
		action = fmt.Sprintf("%s %s", action, style.ColorYellow(fmt.Sprintf("#%d", *ev.PRNumber)))
	}
	line := fmt.Sprintf("%s → %s  %s", style.ColorBranchNamePlain(name, style.BranchStyleOpts{IsCurrent: ev.IsCurrent}), style.ColorBranchNameWithTrunk(base, style.BranchStyleOpts{IsTrunk: base == p.trunk}), colorAction(ev.Action, action))
	line += p.planDetails(ev)
	if ev.Empty {
		line += " " + style.ColorDim("(empty)")
	}
	p.out.Info("%s", line)
	p.printRegenerated(ev)
}

func (p *planPrinter) planDetails(ev submit.BranchPlanEvent) string {
	if ev.Draft {
		return " (draft)"
	}
	if ev.PreviousBase != "" && ev.Base != "" && ev.PreviousBase != ev.Base {
		return " (base was " + p.name(ev.PreviousBase) + ")"
	}
	return ""
}

// Prefer the target resolved during planning over the pre-restack snapshot.
func (p *planPrinter) planBase(ev submit.BranchPlanEvent) string {
	if ev.Base != "" {
		return p.name(ev.Base)
	}
	if parent := p.parents[ev.BranchName]; parent != "" {
		return p.name(parent)
	}
	if p.trunk != "" {
		return p.trunk
	}
	return "trunk"
}

// pad right-pads name with spaces to nameWidth so the action column aligns.
func (p *planPrinter) pad(name string, ns nameStyle, current bool) string {
	padded := name
	if gap := p.nameWidth - lipgloss.Width(name); gap > 0 {
		padded += strings.Repeat(" ", gap)
	}
	if ns == nameStyleDim {
		return style.ColorDim(padded)
	}
	return style.ColorBranchNamePlain(padded, style.BranchStyleOpts{IsCurrent: current})
}

// Only unchanged PRs count toward the "unchanged" total.
func (p *planPrinter) skippedCount() int {
	n := 0
	for _, ev := range p.events {
		if ev.Skipped && ev.SkipReason == engine.ReasonNoChanges {
			n++
		}
	}
	return n
}

type skippedPlanGroup struct {
	reason string
	events []submit.BranchPlanEvent
}

func (p *planPrinter) partition() ([]submit.BranchPlanEvent, []skippedPlanGroup) {
	active := make([]submit.BranchPlanEvent, 0, len(p.events))
	groups := []skippedPlanGroup{}
	groupIndex := map[string]int{}
	for _, ev := range p.events {
		if !ev.Skipped {
			active = append(active, ev)
			continue
		}
		reason := ev.SkipReason
		if reason == "" {
			reason = "skipped"
		}
		idx, ok := groupIndex[reason]
		if !ok {
			idx = len(groups)
			groupIndex[reason] = idx
			groups = append(groups, skippedPlanGroup{reason: reason})
		}
		groups[idx].events = append(groups[idx].events, ev)
	}
	return active, groups
}

func sectionHeader(label string, count int, muted bool) string {
	text := fmt.Sprintf("%s (%d)", label, count)
	if muted {
		return style.ColorDim(text)
	}
	return style.ColorCyan(text)
}

func skipGroupTitle(reason string) string {
	switch reason {
	case engine.ReasonNoChanges:
		return "No changes"
	case "no existing PR":
		return "No existing PR"
	case "":
		return "Skipped"
	default:
		return "Skipped: " + reason
	}
}

func colorAction(action engine.SubmitAction, text string) string {
	switch action {
	case engine.SubmitActionCreate:
		return style.ColorGreen(text)
	case engine.SubmitActionUpdate:
		return style.ColorCyan(text)
	default:
		return style.ColorDim(text)
	}
}

// SimpleSubmitHandler implements submit.Handler with line-by-line output
type SimpleSubmitHandler struct {
	common.BaseHandler
	plan  planPrinter
	items map[string]*branchItem
	order []string
}

type branchItem struct {
	name         string
	action       engine.SubmitAction
	prNumber     *git.PRNumber
	url          string
	status       submitComponent.Status
	err          error
	reportedDone bool
}

// NewSimpleSubmitHandler creates a new simple submit handler
func NewSimpleSubmitHandler(out output.Output, verbosity SubmitVerbosity) *SimpleSubmitHandler {
	return &SimpleSubmitHandler{
		BaseHandler: common.NewBaseHandler(out),
		plan:        planPrinter{out: out, verbose: verbosity.verbose(), fullNames: true},
		items:       make(map[string]*branchItem),
	}
}

// OnEvent handles events from the submit action
func (h *SimpleSubmitHandler) OnEvent(e submit.Event) {
	h.Lock()
	defer h.Unlock()

	switch ev := e.(type) {
	case submit.StackDisplayEvent:
		// The stack and plan print as one merged list once plan events arrive.
		h.plan.SetStack(ev.Stack)

	case submit.RestackEvent:
		if ev.Started {
			h.Output.Info("Restacking branches before submitting...")
		}
		// No output for completion

	case submit.RestackBranchEvent:
		printRestackRow(h.Output, ev.RestackBranchEvent)

	case submit.PreparingEvent:
		// Skip - we'll show progress during actual submission

	case submit.PushEvent:
		// The batched push is often the slowest step; give CI logs a line.
		if !ev.Completed {
			h.Output.Info("Pushing %d %s...", ev.BranchCount, actions.Pluralize("branch", ev.BranchCount))
		}

	case submit.BranchPlanEvent:
		h.plan.AddLine(ev)

	case submit.PlanningCompleteEvent:
		h.plan.Flush()

	case submit.SubmissionStartEvent:
		h.plan.Flush()
		h.order = h.order[:0]
		for _, branch := range ev.Branches {
			h.items[branch.Name] = &branchItem{
				name:     branch.Name,
				action:   branch.Action,
				prNumber: branch.PRNumber,
				status:   submitComponent.StatusPending,
			}
			h.order = append(h.order, branch.Name)
		}
		if h.plan.verbose {
			h.Output.Newline()
			if !h.plan.solo {
				h.Output.Info("Submitting %d %s", len(ev.Branches), actions.Pluralize("branch", len(ev.Branches)))
			}
		} else {
			h.Output.Info("Submitting %d %s...", len(ev.Branches), actions.Pluralize("PR", len(ev.Branches)))
		}

	case submit.BranchProgressEvent:
		item := h.items[ev.BranchName]
		if item == nil {
			return
		}
		item.status = submitComponent.Status(ev.Status)
		if ev.URL != "" {
			item.url = ev.URL
		}
		if ev.Error != nil {
			item.err = ev.Error
		}

		switch ev.Status {
		case submit.StatusSubmitting:
			// Quiet: line-by-line output has no animation, so the transitional
			// state adds noise without information; only terminal states print.

		case submit.StatusSyncing:
			// Quiet: the metadata footer sync carries no new information; the
			// branch result was already reported when it first reached done.

		case submit.StatusDone:
			// The footer sync re-emits done; only report a branch once.
			if item.reportedDone {
				return
			}
			item.reportedDone = true
			// Compact and solo output defer successful rows until completion.
			if !h.plan.verbose || h.plan.solo {
				return
			}
			actionDone := "created"
			if item.action == engine.SubmitActionUpdate {
				actionDone = "updated"
			}
			detail := actionDone
			if ref := submitComponent.PRRef(item.toSubmitItem()); ref != "" {
				detail = ref + " " + actionDone
			}
			h.Output.Info("  ✓ %s %s", h.plan.name(ev.BranchName), detail)
			// A newly created PR is the one the user needs to open; updated
			// PRs rarely need their URL re-pasted.
			if item.action == engine.SubmitActionCreate && item.url != "" {
				h.Output.Info("     %s", item.url)
			}

		case submit.StatusError:
			if h.plan.solo {
				h.Output.Info("  ✗ failed: %v", ev.Error)
				return
			}
			h.Output.Info("  ✗ %s failed: %v", h.plan.name(ev.BranchName), ev.Error)
		}

	case submit.BranchWarningEvent:
		h.Output.Warn("%s: %s", h.plan.name(ev.BranchName), ev.Warning)

	case submit.GitHubStackSyncedEvent:
		h.Output.Success("%s native GitHub Stack #%d from %s.", githubStackActionLabel(ev.Action), ev.Number, formatGitHubStackPRs(ev.PullRequests))

	case submit.GitHubStackSkippedEvent:
		h.Output.Warn("Skipped native GitHub Stack sync: %s", ev.Reason)

	case submit.CompletionEvent:
		h.plan.Flush()
		switch ev.Outcome {
		case submit.OutcomeComplete:
			if !h.plan.verbose {
				if summary := submitComponent.FormatOutcomeSummary(h.submitItems(), ev.Duration); summary != "" {
					h.Output.Info("%s", summary)
				}
				h.printPRResults()
				return
			}
			if summary := h.completionSummary(); summary != "" {
				h.Output.Newline()
				h.Output.Info("%s", summary)
			}
			// The solo summary already names the single result; a count line
			// would just restate it.
			if !h.plan.solo {
				if closing := submitComponent.FormatClosingSummary(h.submitItems(), h.plan.skippedCount(), ev.Duration); closing != "" {
					h.Output.Newline()
					h.Output.Info("%s", closing)
				}
			}
		case submit.OutcomeOnTrunk:
			printOnTrunkGuidance(h.Output, ev.Message)
		case submit.OutcomeFailed:
			// The CLI reports the error. Keep any successes we haven't
			// streamed, even when only the final metadata push failed.
			if !h.plan.verbose || h.plan.solo {
				h.printPRResults()
			}
		default:
			// Dry run, all up to date, canceled, nothing to submit: print the
			// outcome so the run doesn't end silently.
			if ev.Outcome == submit.OutcomeUpToDate && h.plan.explainedSkip {
				return
			}
			if ev.Outcome == submit.OutcomeUpToDate && !h.plan.verbose {
				h.Output.Info("✓ Nothing to submit")
			} else if ev.Message != "" {
				h.Output.Info("%s", ev.Message)
			}
		}
	}
}

// completionSummary renders the post-submit result for a solo submit (ref +
// URL together). A stack submit already streamed one line per branch — with
// URLs on creates — so repeating them as a block would double the list.
func (h *SimpleSubmitHandler) completionSummary() string {
	if h.plan.solo {
		return submitComponent.FormatSoloSummary(h.submitItems())
	}
	return ""
}

// printOnTrunkGuidance explains that submit does nothing from trunk and points
// the user at the next step. headline carries the trunk-aware first line from
// the action.
func printOnTrunkGuidance(out output.Output, headline string) {
	if headline != "" {
		out.Info("%s", headline)
	}
	out.Tip("Check out a branch to submit its stack, or create one:")
	out.Info("  stackit checkout <branch>")
	out.Info("  stackit create -m \"feat: ...\"")
}

func (h *SimpleSubmitHandler) printPRResults() {
	if rows := submitComponent.FormatPRResults(h.submitItems(), submitComponent.PRLinksPlain); rows != "" {
		h.Output.Info("%s", rows)
	}
}

func (h *SimpleSubmitHandler) submitItems() []submitComponent.Item {
	items := make([]submitComponent.Item, 0, len(h.order))
	for _, name := range h.order {
		item := h.items[name]
		if item == nil {
			continue
		}
		items = append(items, item.toSubmitItem())
	}
	return items
}

func (i *branchItem) toSubmitItem() submitComponent.Item {
	if i == nil {
		return submitComponent.Item{}
	}
	return submitComponent.Item{
		BranchName: i.name,
		Action:     i.action,
		PRNumber:   i.prNumber,
		Status:     i.status,
		URL:        i.url,
		Error:      i.err,
	}
}

// Confirm prompts for confirmation - in non-TTY mode, uses default
func (h *SimpleSubmitHandler) Confirm(_ string, defaultYes bool) (bool, error) {
	// Non-interactive, use default
	return defaultYes, nil
}

// submitRunner is the slice of *tui.Runner the interactive handler drives;
// tests substitute a tui.MockRunner.
type submitRunner interface {
	tui.Sender
	Start()
	IsRunning() bool
}

// InteractiveSubmitHandler implements submit.Handler with bubbletea for animated progress
type InteractiveSubmitHandler struct {
	runner           submitRunner
	promptConfirm    func(message string, defaultYes bool) (bool, error)
	model            *submitComponent.Model
	out              output.Output
	plan             planPrinter
	inSubmitPhase    bool
	githubStacks     []submit.GitHubStackSyncedEvent
	githubStackSkips []string
	preparingMu      sync.Mutex
	preparingTimer   *time.Timer
	preparingDelay   time.Duration
}

// NewInteractiveSubmitHandler creates a new interactive submit handler
func NewInteractiveSubmitHandler(runner submitRunner, model *submitComponent.Model, out output.Output, verbosity SubmitVerbosity) *InteractiveSubmitHandler {
	return &InteractiveSubmitHandler{
		runner: runner,
		// Late-bound so a stubbed tui.PromptConfirm still takes effect.
		promptConfirm: func(message string, defaultYes bool) (bool, error) {
			return tui.PromptConfirm(message, defaultYes)
		},
		model:          model,
		out:            out,
		plan:           planPrinter{out: out, verbose: verbosity.verbose()},
		preparingDelay: preparationNoticeDelay,
	}
}

// OnEvent handles events from the submit action
func (h *InteractiveSubmitHandler) OnEvent(e submit.Event) {
	switch ev := e.(type) {
	case submit.StackDisplayEvent:
		// The stack and plan print as plain lines (see planPrinter); the TUI
		// only starts once there are branches to submit, so runs with no work
		// to do never flash the bubbletea startup/teardown sequence.
		h.plan.SetStack(ev.Stack)

	case submit.RestackEvent:
		if ev.Started {
			h.out.Info("Restacking branches before submitting...")
		}
		// No output for completion

	case submit.RestackBranchEvent:
		// The TUI has not started yet (it waits for branches to submit), so
		// restack rows print as plain lines.
		printRestackRow(h.out, ev.RestackBranchEvent)

	case submit.PreparingEvent:
		if ev.Completed {
			h.StopPreparationNotice()
		} else {
			h.startPreparationNotice()
		}

	case submit.PushEvent:
		message := ""
		if !ev.Completed {
			message = fmt.Sprintf("Pushing %d %s...", ev.BranchCount, actions.Pluralize("branch", ev.BranchCount))
		}
		h.runner.Send(submitComponent.ActivityMsg{Message: message})

	case submit.BranchPlanEvent:
		h.plan.AddLine(ev)

	case submit.PlanningCompleteEvent:
		h.plan.Flush()

	case submit.SubmissionStartEvent:
		h.plan.Flush()
		h.inSubmitPhase = true

		items := make([]submitComponent.Item, len(ev.Branches))
		for i, branch := range ev.Branches {
			items[i] = submitComponent.Item{
				BranchName:  branch.Name,
				IsCurrent:   branch.Name == h.plan.current,
				DisplayName: h.plan.name(branch.Name),
				Action:      branch.Action,
				PRNumber:    branch.PRNumber,
				Status:      submitComponent.StatusPending,
			}
		}
		h.model.Items = items
		// Verbose mode retains the traditional solo plan line; default mode is
		// self-contained and keeps the branch name in its progress row.
		h.model.Solo = h.plan.verbose && h.plan.solo

		// Start the TUI now that there's real submission work to animate.
		// Idempotent, so later events that arrive after this are safe.
		h.runner.Start()

	case submit.BranchProgressEvent:
		if !h.inSubmitPhase {
			return
		}

		h.runner.Send(submitComponent.ProgressUpdateMsg{
			BranchName: ev.BranchName,
			Status:     submitComponent.Status(ev.Status),
			URL:        ev.URL,
			Err:        ev.Error,
		})

	case submit.BranchWarningEvent:
		// The runner quiets console output while the TUI runs, so warnings must
		// flow through the model to be rendered and persisted.
		if h.runner.IsRunning() {
			h.runner.Send(submitComponent.WarningMsg{
				BranchName: ev.BranchName,
				Warning:    ev.Warning,
			})
			return
		}
		h.out.Warn("%s: %s", h.plan.name(ev.BranchName), ev.Warning)

	case submit.GitHubStackSyncedEvent:
		if h.runner.IsRunning() {
			h.githubStacks = append(h.githubStacks, ev)
			return
		}
		h.out.Success("%s native GitHub Stack #%d from %s.", githubStackActionLabel(ev.Action), ev.Number, formatGitHubStackPRs(ev.PullRequests))

	case submit.GitHubStackSkippedEvent:
		if h.runner.IsRunning() {
			h.githubStackSkips = append(h.githubStackSkips, ev.Reason)
			return
		}
		h.out.Warn("Skipped native GitHub Stack sync: %s", ev.Reason)

	case submit.CompletionEvent:
		h.StopPreparationNotice()
		h.plan.Flush()
		// If the submission phase never started (nothing to submit, dry run,
		// canceled), the TUI isn't running — print the outcome plainly.
		if !h.runner.IsRunning() {
			if ev.Outcome == submit.OutcomeOnTrunk {
				printOnTrunkGuidance(h.out, ev.Message)
				return
			}
			if ev.Outcome == submit.OutcomeUpToDate && h.plan.explainedSkip {
				return
			}
			if ev.Outcome == submit.OutcomeUpToDate && !h.plan.verbose {
				h.out.Info("✓ Nothing to submit")
			} else if ev.Outcome != submit.OutcomeFailed && ev.Message != "" {
				h.out.Info("%s", ev.Message)
			}
			return
		}
		h.runner.Send(submitComponent.ProgressCompleteMsg{
			Failed:  ev.Outcome == submit.OutcomeFailed,
			Skipped: h.plan.skippedCount(),
			Elapsed: ev.Duration,
		})
		h.runner.Wait()
		h.printNativeStackEvents()
	}
}

// startPreparationNotice leaves quick no-op submissions silent. Preparation
// uses regular output so validation warnings remain visible before the TUI starts.
func (h *InteractiveSubmitHandler) startPreparationNotice() {
	h.preparingMu.Lock()
	defer h.preparingMu.Unlock()
	if h.preparingTimer != nil {
		h.preparingTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(h.preparingDelay, func() {
		h.preparingMu.Lock()
		defer h.preparingMu.Unlock()
		// A stopped or replaced timer can still fire once Stop loses the race;
		// only the timer that is still current may print.
		if h.preparingTimer != timer {
			return
		}
		h.out.Info("Checking remote branches and PR status...")
		h.preparingTimer = nil
	})
	h.preparingTimer = timer
}

// StopPreparationNotice cancels a pending preparation notice. It runs when
// preparation ends, before any prompt, and from NewSubmitUI's stop function on
// every exit. The lock also waits out a notice already being printed, so
// nothing prints over a prompt or the TUI.
func (h *InteractiveSubmitHandler) StopPreparationNotice() {
	h.preparingMu.Lock()
	defer h.preparingMu.Unlock()
	if h.preparingTimer != nil {
		h.preparingTimer.Stop()
		h.preparingTimer = nil
	}
}

func (h *InteractiveSubmitHandler) printNativeStackEvents() {
	for _, stack := range h.githubStacks {
		h.out.Success("%s native GitHub Stack #%d from %s.", githubStackActionLabel(stack.Action), stack.Number, formatGitHubStackPRs(stack.PullRequests))
	}
	for _, reason := range h.githubStackSkips {
		h.out.Warn("Skipped native GitHub Stack sync: %s", reason)
	}
}

func formatGitHubStackPRs(pullRequests []git.PRNumber) string {
	formatted := make([]string, len(pullRequests))
	for i, number := range pullRequests {
		formatted[i] = fmt.Sprintf("#%d", number)
	}
	return strings.Join(formatted, " → ")
}

func githubStackActionLabel(action github.StackSyncAction) string {
	switch action {
	case github.StackSyncCreated:
		return "Created"
	case github.StackSyncExtended:
		return "Extended"
	case github.StackSyncRebuilt:
		return "Rebuilt"
	default:
		return "Already linked to"
	}
}

// Confirm prompts for user confirmation
func (h *InteractiveSubmitHandler) Confirm(message string, defaultYes bool) (bool, error) {
	h.StopPreparationNotice()
	h.runner.Pause()
	confirmed, err := h.promptConfirm(message, defaultYes)
	h.runner.Resume()
	return confirmed, err
}

// IsInteractive returns true - interactive handler supports prompts.
func (h *InteractiveSubmitHandler) IsInteractive() bool {
	return true
}

// printRegenerated shows editable replacement text, without generated footers.
func (p *planPrinter) printRegenerated(ev submit.BranchPlanEvent) {
	if ev.Regenerated == nil {
		return
	}
	p.out.Info("    PR title: %s", ev.Regenerated.Title)
	p.out.Info("    PR description:")
	if ev.Regenerated.Body == "" {
		p.out.Info("      (empty)")
		return
	}
	for line := range strings.SplitSeq(ev.Regenerated.Body, "\n") {
		p.out.Info("      %s", line)
	}
}

// printRestackRow prints a pre-submit restack row the way standalone restack
// does: movement and problems only, never a plain "up to date".
func printRestackRow(out output.Output, event actions.RestackBranchEvent) {
	if event.IsPlainUpToDate() {
		return
	}
	for _, line := range common.FormatRestackLines(event) {
		out.Info("%s", line)
	}
}
