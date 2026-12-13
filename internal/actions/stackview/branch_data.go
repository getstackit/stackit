package stackview

// LocalStackStatus is a stack's status judged from local branch state only.
type LocalStackStatus string

// LocalStackStatus values. The strings match shippable.Status on purpose so
// the web UI can style both, but the rules differ — see LocalStatus.
const (
	LocalStackShippable  LocalStackStatus = "shippable"
	LocalStackPending    LocalStackStatus = "pending"
	LocalStackBlocked    LocalStackStatus = "blocked"
	LocalStackIncomplete LocalStackStatus = "incomplete"
)

// LocalStatus classifies a stack from local metadata alone: locked →
// blocked, needs restack → pending, missing PR → incomplete, else shippable.
//
// This is deliberately not shippable.determineStatus, which classifies from
// forge state (CI checks, review decision, draft, pushed-vs-remote) and is
// what `merge`/the dashboard use to decide what can actually ship. This one
// needs no network and backs the API's stack summaries; the two can disagree
// (e.g. a locked stack with green CI, or a failing-CI stack that is up to
// date locally).
func (s Stack) LocalStatus() LocalStackStatus {
	allHavePR := true
	anyNeedsRestack := false
	anyLocked := false

	for branch := range s.stack.DisplayBranches() {
		if s.view.snapshot.NeedsRestack(branch.Name) {
			anyNeedsRestack = true
		}
		if branch.LockReason.IsLocked() {
			anyLocked = true
		}
		if !branch.HasPR() {
			allHavePR = false
		}
	}

	switch {
	case anyLocked:
		return LocalStackBlocked
	case anyNeedsRestack:
		return LocalStackPending
	case !allHavePR:
		return LocalStackIncomplete
	default:
		return LocalStackShippable
	}
}
