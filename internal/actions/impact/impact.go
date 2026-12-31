// Package impact previews a stack edit without changing user refs or indexes.
package impact

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/session"
)

const fold = "fold"

type Request struct {
	Operation, Target, Onto string
	Order                   []string
	All, Update, Keep       bool
}

type Report struct {
	Operation string      `json:"operation"`
	Target    string      `json:"target"`
	Branches  []Effect    `json:"branches"`
	Worktrees []Dependent `json:"worktrees"`
	OpenPRs   int         `json:"open_prs"`
	Active    int         `json:"active_worktrees"`
	Conflicts int         `json:"conflicts"`
}

type Effect struct {
	Branch   string        `json:"branch"`
	Parent   string        `json:"parent,omitempty"`
	Action   string        `json:"action"`
	Status   string        `json:"status"`
	Reason   string        `json:"reason,omitempty"`
	Files    []string      `json:"files,omitempty"`
	PR       *git.PRNumber `json:"pr,omitempty"`
	Worktree string        `json:"dependent_worktree,omitempty"`
}

type Dependent struct {
	Name    string          `json:"name"`
	From    string          `json:"from"`
	Session *session.Record `json:"session,omitempty"`
}

type planner struct {
	Request
	eng      engine.Engine
	graph    *engine.StackSnapshot
	sim      *git.WorktreeComparison
	owners   map[string]engine.WorktreeInfo
	children map[string][]string
	report   Report
	seen     map[string]bool
}

func Plan(ctx context.Context, eng engine.Engine, req Request) (report *Report, err error) {
	g := eng.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	if req.Target == "" {
		req.Target = g.CurrentBranch()
	}
	target, ok := g.Branch(req.Target)
	if !ok || target.IsWorktreeAnchor() || req.Target == g.TrunkName() {
		return nil, fmt.Errorf("expected a tracked stack branch, got %q", req.Target)
	}
	managed, err := eng.ListManagedWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	sim, err := git.NewWorktreeComparison(eng.RepoRoot())
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, sim.Close()) }()
	p := planner{Request: req, eng: eng, graph: g, sim: sim, owners: map[string]engine.WorktreeInfo{}, children: map[string][]string{}, seen: map[string]bool{},
		report: Report{Operation: req.Operation, Target: req.Target, Branches: []Effect{}, Worktrees: []Dependent{}}}
	for _, wt := range managed {
		p.owners[wt.AnchorBranch] = wt
	}
	root, parent := req.Target, target.Parent
	parents := map[string]string{}
	switch req.Operation {
	case "move":
		parent = req.Onto
	case fold:
		root = target.Parent
		b, _ := g.Branch(root)
		parent = b.Parent
	case "reorder":
		parent = g.TrunkName()
		root = ""
		for _, name := range req.Order {
			b, _ := g.Branch(name)
			if root == "" && b.Parent != parent {
				root = name
			}
			parents[name] = parent
			parent = name
		}
		if root == "" {
			return &p.report, nil
		}
		parent = parents[root]
	}
	for _, name := range g.BranchNames() {
		b, _ := g.Branch(name)
		if b.IsWorktreeAnchor() {
			continue
		}
		from := b.Parent
		if parents[name] != "" {
			from = parents[name]
		}
		p.children[from] = append(p.children[from], name)
	}
	var onto string
	if req.Operation == "move" || req.Operation == "reorder" {
		onto, err = eng.GetBranch(parent).Revision(ctx)
		if err != nil {
			return nil, err
		}
	}
	p.visit(ctx, root, parent, onto, "", "")
	return &p.report, ctx.Err()
}

// Walk the proposed graph parent first. Crossing an anchor describes a
// subsequent restack in that checkout, never a direct change to its refs.
func (p *planner) visit(ctx context.Context, name, parent, onto, blocked, owner string) {
	if p.seen[name] || ctx.Err() != nil {
		return
	}
	p.seen[name] = true
	b, _ := p.graph.Branch(name)
	e := Effect{Branch: name, Parent: parent, Status: "clean", Action: "restack", Worktree: owner}
	if pr := b.PRInfo(); pr != nil && pr.State == git.PRStateOpen && pr.Number != nil {
		e.PR = pr.Number
		p.report.OpenPRs++
	}
	if name == p.Target {
		e.Action = p.Operation
	}
	if p.Operation == fold {
		target, _ := p.graph.Branch(p.Target)
		if name == target.Parent || name == p.Target {
			e.Action = "combine"
			if (name == p.Target) != p.Keep {
				e.Action = "delete"
			}
		}
	}
	head, err := p.eng.GetBranch(name).Revision(ctx)
	res := git.ReplayResult{Tip: head}
	switch {
	case blocked != "":
		e.Status, e.Reason = "blocked", "depends on "+blocked
	case b.Frozen || b.LockReason.IsLocked():
		e.Status, e.Reason = "blocked", "frozen or locked"
	case err != nil:
		e.Status = "unknown"
	case p.Operation == "impact":
		e.Status = "affected"
	case p.Operation == "modify" && name == p.Target:
		res, err = p.sim.PreviewModification(ctx, head, p.All, p.Update)
	case p.Operation == fold && e.Action != "restack":
		if name == p.Target {
			res.Tip = onto
		} else {
			var tip string
			tip, err = p.eng.GetBranch(p.Target).Revision(ctx)
			if err == nil {
				if p.Keep {
					head, tip = tip, head
				}
				res, err = p.sim.PreviewMerge(ctx, head, tip)
			}
		}
	case onto != "":
		res, err = p.sim.Replay(ctx, b.ParentBranchRevision, head, onto)
	}
	if err != nil {
		e.Status, e.Reason = "unknown", "could not simulate replay"
	} else if len(res.Conflicts) > 0 {
		e.Status, e.Files = "conflict", res.Conflicts
		p.report.Conflicts++
	}
	if e.Status != "clean" && e.Status != "affected" {
		blocked = name
	}
	if p.Operation == fold {
		target, _ := p.graph.Branch(p.Target)
		if p.Keep && parent == target.Parent {
			e.Parent = p.Target
			if name == p.Target {
				grandparent, _ := p.graph.Branch(target.Parent)
				e.Parent = grandparent.Parent
			}
		} else if !p.Keep && parent == p.Target {
			e.Parent = target.Parent
		}
	}
	p.report.Branches = append(p.report.Branches, e)
	slices.Sort(p.children[name])
	for _, child := range p.children[name] {
		p.visit(ctx, child, name, res.Tip, blocked, owner)
	}
	for _, anchor := range p.graph.WorktreeDependents(name) {
		wt, ok := p.owners[anchor]
		dep := Dependent{Name: anchor, From: name}
		if ok {
			dep.Name = wt.DisplayName()
			dep.Session = session.Read(wt.Path)
			if dep.Session != nil && (dep.Session.State == session.Running || dep.Session.State == session.Starting) {
				p.report.Active++
			}
		}
		p.report.Worktrees = append(p.report.Worktrees, dep)
		for _, child := range p.children[anchor] {
			p.visit(ctx, child, name, res.Tip, blocked, dep.Name)
		}
	}
}
