package mergestatus

import (
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

type Report struct {
	Stacks     []Stack `json:"stacks"`
	Shippable  int     `json:"shippable_count"`
	Pending    int     `json:"pending_count"`
	Blocked    int     `json:"blocked_count"`
	Incomplete int     `json:"incomplete_count"`
	Unknown    int     `json:"unknown_count"`
	Ready      int     `json:"ready_count"`
	Warning    string  `json:"warning,omitempty"`
}

type Blocker struct {
	Branch string       `json:"branch"`
	Number git.PRNumber `json:"pr_number,omitempty"`
	Reason string       `json:"reason"`
}

type Stack struct {
	Root       string    `json:"root_branch"`
	Branches   []string  `json:"all_branches"`
	PRCount    int       `json:"pr_count"`
	Scope      string    `json:"scope,omitempty"`
	Status     string    `json:"status"`
	Author     string    `json:"author,omitempty"`
	Title      string    `json:"pr_title,omitempty"`
	ApprovalOK bool      `json:"approval_ok"`
	GitHubCIOK bool      `json:"github_ci_ok"`
	Blockers   []Blocker `json:"blocking_prs"`
	Entries    []Entry   `json:"entries"`
	Drainable  int       `json:"drainable_depth"`
}

type node struct {
	entry    Entry
	children []*node
	scope    string
	parent   *node
}

// Build joins local metadata onto the open PR graph without creating refs.
// Keep whole stacks containing a viewer PR so cross-author dependencies survive.
func Build(snapshot *engine.StackSnapshot, tips engine.RevisionMap, inv *github.MergeInventory, all bool) Report {
	r := Report{Stacks: []Stack{}}
	var nodes []*node
	byHead := map[string]*node{}
	viewer := ""
	if inv != nil {
		viewer = inv.Viewer
		// Ambiguous heads cannot determine a unique parent. Fork heads
		// live in another repository and never own a local base ref.
		for _, pr := range inv.PRs {
			n := &node{entry: Entry{Number: pr.Number}}
			nodes = append(nodes, n)
			if !pr.IsCrossRepository {
				if _, exists := byHead[pr.HeadRefName]; exists {
					byHead[pr.HeadRefName] = nil
				} else {
					byHead[pr.HeadRefName] = n
				}
			}
		}
		for i, p := range inv.PRs {
			n := nodes[i]
			n.parent = byHead[p.BaseRefName]
			var parent git.PRNumber
			if n.parent != nil {
				parent = n.parent.entry.Number
			}
			n.entry = assess(p, parent)
			if _, ambiguous := byHead[p.BaseRefName]; ambiguous && n.parent == nil {
				n.entry.State, n.entry.Reason = Unknown, "ambiguous_base"
			}
			if byHead[p.HeadRefName] == n {
				if b, ok := snapshot.Branch(p.HeadRefName); ok && b.Parent != "" {
					n.scope = b.Scope.String()
					n.entry.Local = true
					n.entry.LocalBase = snapshot.PRBase(b.Name)
					n.entry.Diverged = n.entry.LocalBase != p.BaseRefName || tips[b.Name] == "" || tips[b.Name] != p.HeadRefOID
				}
			}
		}
	}
	// Index local entries before linking them. A dependent worktree can
	// precede its source stack, and only GitHub can supply a PR's parent.
	firstLocal := len(nodes)
	for _, stack := range snapshot.IndependentStacks() {
		for _, name := range stack.Branches() {
			if _, exists := byHead[name]; exists {
				continue
			}
			b, _ := snapshot.Branch(name)
			if b.IsWorktreeAnchor() {
				continue
			}
			e := Entry{Branch: name, Base: snapshot.PRBase(name), Local: true, State: Unpublished, Reason: "no_pr"}
			if pr := b.PRInfo(); pr != nil && pr.Number != nil && inv == nil {
				e.Number, e.Title, e.URL = *pr.Number, pr.Title, pr.URL
				e.State, e.Reason = Unknown, string(Unknown)
			}
			n := &node{entry: e, scope: b.Scope.String()}
			nodes = append(nodes, n)
			byHead[name] = n
		}
	}
	for _, n := range nodes[firstLocal:] {
		n.parent = byHead[n.entry.Base]
		if n.parent != nil {
			n.entry.Parent = n.parent.entry.Number
		}
	}
	for _, n := range nodes {
		if n.parent != nil {
			n.parent.children = append(n.parent.children, n)
		}
	}
	seen := map[*node]bool{}
	add := func(root *node) {
		s := Stack{Root: root.entry.Branch, Scope: root.scope, Title: root.entry.Title, Author: root.entry.Author, ApprovalOK: true, GitHubCIOK: true, Blockers: []Blocker{}}
		mine := all || inv == nil
		var visit func(*node, int)
		visit = func(n *node, depth int) {
			if seen[n] {
				return
			}
			seen[n] = true
			e := n.entry
			e.Depth = depth
			mine = mine || e.Number == 0 || strings.EqualFold(e.Author, viewer)
			s.Entries = append(s.Entries, e)
			for _, c := range n.children {
				visit(c, depth+1)
			}
		}
		visit(root, 0)
		if !mine {
			return
		}
		s.summarize(&r, snapshot)
		r.Stacks = append(r.Stacks, s)
	}
	for _, n := range nodes {
		if n.parent == nil {
			add(n)
		}
	}
	// Cyclic PR bases have no root. Surface them without suggesting a merge.
	for _, n := range nodes {
		if !seen[n] {
			n.entry.State, n.entry.Reason = Unknown, "cyclic_base"
			add(n)
		}
	}
	slices.SortStableFunc(r.Stacks, func(a, b Stack) int {
		if (a.Entries[0].State == Ready) != (b.Entries[0].State == Ready) {
			if a.Entries[0].State == Ready {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Root, b.Root)
	})
	return r
}

func (s *Stack) summarize(r *Report, snapshot *engine.StackSnapshot) {
	canDrain := s.Entries[0].Base == snapshot.TrunkName()
	var blocked, unknown, incomplete, pending bool
	children := map[git.PRNumber]int{}
	for _, e := range s.Entries {
		children[e.Parent]++
	}
	for i, e := range s.Entries {
		s.Branches = append(s.Branches, e.Branch)
		if e.Number != 0 {
			s.PRCount++
		}
		if e.State == Ready {
			r.Ready++
		}
		if e.State != Ready && e.State != Waiting {
			s.Blockers = append(s.Blockers, Blocker{e.Branch, e.Number, e.Reason})
		}
		if e.Diverged {
			s.Blockers = append(s.Blockers, Blocker{e.Branch, e.Number, "not_pushed"})
		}
		s.ApprovalOK = s.ApprovalOK && e.State != Unknown && e.ReviewDecision != github.ReviewDecisionReviewRequired && e.ReviewDecision != github.ReviewDecisionChangesRequested && e.Number != 0
		s.GitHubCIOK = s.GitHubCIOK && !e.ChecksUnknown && e.State != Unknown && len(e.Failed)+len(e.Pending) == 0 && e.Number != 0
		blocked = blocked || e.State == Blocked || e.Diverged
		unknown = unknown || e.State == Unknown
		incomplete = incomplete || e.State == Unpublished || e.State == Draft
		pending = pending || e.State == Review || e.State == Running
		canDrain = canDrain && snapshot.WorktreeDependency(e.Branch) == "" && !e.Diverged && !e.Fork && e.Depth == i && (e.State == Ready || e.State == Waiting)
		if canDrain {
			s.Drainable++
			if children[e.Number] > 1 {
				canDrain = false
			}
		}
	}
	switch {
	case blocked:
		s.Status = "blocked"
		r.Blocked++
	case unknown:
		s.Status = string(Unknown)
		r.Unknown++
	case incomplete:
		s.Status = "incomplete"
		r.Incomplete++
	case pending:
		s.Status = "pending"
		r.Pending++
	default:
		s.Status = "shippable"
		r.Shippable++
	}
}
