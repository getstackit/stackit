package stackview

import (
	"context"
	"iter"
	"slices"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

// View binds an ordered selection to the display snapshot that produced it.
// Local summaries need no remote reads. WithDetails enriches a copy.
type View struct {
	snapshot engine.DisplaySnapshot
	stacks   engine.Stacks
	names    engine.BranchNames
	branches map[string]engine.BranchDisplay
	checks   github.ChecksByBranch
}

// ForStacks selects independent stacks in display order, or just the named root.
func ForStacks(snapshot engine.DisplaySnapshot, root string) (View, bool) {
	if root == "" {
		return View{snapshot: snapshot, stacks: snapshot.IndependentStacks()}, true
	}
	stack, ok := snapshot.Stack(root)
	if !ok {
		return View{}, false
	}
	return View{snapshot: snapshot, stacks: engine.Stacks{stack}}, true
}

// ForBranches selects tracked branches in repository order, or just the named branch.
func ForBranches(snapshot engine.DisplaySnapshot, name string) (View, bool) {
	if name != "" {
		if b, ok := snapshot.Branch(name); !ok || b.Parent == "" {
			return View{}, false
		}
		return View{snapshot: snapshot, names: engine.BranchNames{name}}, true
	}
	names := slices.DeleteFunc(snapshot.BranchNames(), func(name string) bool {
		b, _ := snapshot.Branch(name)
		return b.Parent == ""
	})
	return View{snapshot: snapshot, names: names}, true
}

// WithDetails batches checks and Git reads across the entire selection.
// GitHub is optional and check failures are best effort.
func (v View) WithDetails(ctx context.Context, eng engine.DisplayReader, gh github.ChecksReader) View {
	names := v.names
	if v.stacks != nil {
		names = v.stacks.AllBranchNames()
	}
	if len(names) == 0 {
		return v
	}
	v.checks = nil
	if gh != nil {
		v.checks, _ = gh.BatchGetPRChecksStatus(ctx, names)
	}
	v.branches = eng.ReadDisplayBranches(ctx, v.snapshot, names)
	return v
}

// Stack couples a selected stack to its request's local and remote observations.
type Stack struct {
	stack engine.Stack
	view  *View
}

// Stacks returns the selected independent stacks, including empty worktrees.
func (v View) Stacks() []Stack {
	stacks := make([]Stack, len(v.stacks))
	for i, stack := range v.stacks {
		stacks[i] = Stack{stack: stack, view: &v}
	}
	return stacks
}

// Root returns the root's captured branch facts.
func (s Stack) Root() engine.BranchSnapshot { return s.stack.Root() }

// Description returns the captured stack description.
func (s Stack) Description() git.StackDescription { return s.view.snapshot.Description(s.Root().Name) }

// Owner returns the root PR author when known.
func (s Stack) Owner() string {
	if check := s.view.checks.Get(s.Root().Name); check != nil {
		return check.Author
	}
	return ""
}

// DisplayCount excludes a synthetic worktree anchor.
func (s Stack) DisplayCount() int { return s.stack.DisplayCount() }

// PRCount counts recorded PRs across the full stack.
func (s Stack) PRCount() int { return s.stack.PRCount() }

// IsCurrent reports whether the stack contains the captured checkout.
func (s Stack) IsCurrent() bool { return s.stack.IsCurrent() }

// Branches yields the stack's display branches with worktree anchors hidden.
func (s Stack) Branches() iter.Seq[Branch] {
	return func(yield func(Branch) bool) {
		for b := range s.stack.DisplayBranches() {
			if !yield(s.view.branch(b)) {
				return
			}
		}
	}
}

// Branch holds the local facts and optional details for one display row.
type Branch struct {
	engine.BranchSnapshot
	engine.BranchDisplay
	Checks       *github.CheckStatus
	Children     engine.BranchNames
	IsCurrent    bool
	NeedsRestack bool
}

// Branches returns the selected branches with their original parent and depth.
func (v View) Branches() []Branch {
	branches := make([]Branch, len(v.names))
	for i, name := range v.names {
		b, _ := v.snapshot.Branch(name)
		branches[i] = v.branch(b)
	}
	return branches
}

func (v View) branch(b engine.BranchSnapshot) Branch {
	// Keep the mutable parts of display data private even when two branches
	// share a history range or the caller retains a row.
	data := v.branches[b.Name]
	data.Commits = slices.Clone(data.Commits)
	for i, c := range data.Commits {
		data.Commits[i].Parents = slices.Clone(c.Parents)
	}
	var checks *github.CheckStatus
	if status := v.checks.Get(b.Name); status != nil {
		checks = new(*status)
		checks.Checks = slices.Clone(status.Checks)
	}
	return Branch{
		BranchSnapshot: b,
		BranchDisplay:  data,
		Checks:         checks,
		Children:       v.snapshot.Children(b.Name),
		IsCurrent:      b.Name == v.snapshot.CurrentBranch(),
		NeedsRestack:   v.snapshot.NeedsRestack(b.Name),
	}
}
