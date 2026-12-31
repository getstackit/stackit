package worktree

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/worktree/session"
)

type ConflictReport struct {
	Worktree    string            `json:"worktree,omitempty"`
	Conflicts   []Comparison      `json:"conflicts"`
	Independent int               `json:"independent_pairs"`
	Unknown     map[string]string `json:"unknown,omitempty"`
}

type Comparison struct {
	With        string          `json:"with"`
	WithBranch  string          `json:"with_branch"`
	WithSession *session.Record `json:"with_session,omitempty"`
	Worktree    string          `json:"worktree"`
	Branch      string          `json:"branch"`
	Session     *session.Record `json:"session,omitempty"`
	Files       []SharedFile    `json:"files"`
	Reason      string          `json:"reason,omitempty"`
	Kind        string          `json:"kind"`
}

type SharedFile struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

const (
	conflict    = "conflict"
	overlap     = "overlap"
	unknown     = "unknown"
	independent = "independent"
)

type checkout struct {
	name    string
	path    git.WorktreePath
	session *session.Record
	state   git.ComparisonState
	layers  []git.ComparisonLayer
}

func (w *checkout) capture(ctx context.Context, c *git.WorktreeComparison, graph *engine.StackSnapshot, anchor string) string {
	state, err := c.Capture(ctx, w.path)
	if err != nil {
		return "could not read checkout or index"
	}
	w.state = state
	if graph.StackRoot(state.Branch) != anchor {
		return "branch does not belong to the registered stack"
	}
	a, ok := graph.Branch(anchor)
	if !ok || !a.IsWorktreeAnchor() {
		return "invalid anchor"
	}
	base := graph.TrunkName()
	if a.WorktreeBase != "" {
		base = a.ParentBranchRevision
		if _, ok := graph.Branch(a.WorktreeBase); !ok || base == "" {
			return "missing upstream"
		}
	}
	w.layers, err = c.Layers(ctx, state, base)
	if err != nil {
		return "could not determine changes from base"
	}
	return ""
}

// Conflicts performs no merge work during ordinary list or state commands.
func Conflicts(ctx context.Context, eng engine.Engine, selector string) (report *ConflictReport, err error) {
	return compareSelected(ctx, eng, selector, nil)
}

func ScopedConflicts(ctx context.Context, eng engine.Engine, selector, scope string) (*ConflictReport, error) {
	if scope == "" {
		return Conflicts(ctx, eng, selector)
	}
	managed, err := eng.ListManagedWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	selected := map[string]bool{}
	for _, wt := range managed {
		if eng.GetBranch(wt.AnchorBranch).Scope().String() == scope {
			selected[wt.AnchorBranch] = true
		}
	}
	return compareSelected(ctx, eng, selector, selected)
}

func compareSelected(ctx context.Context, eng engine.Engine, selector string, selected map[string]bool) (report *ConflictReport, err error) {
	managed, err := eng.ListManagedWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	if selected != nil {
		managed = slices.DeleteFunc(managed, func(w engine.WorktreeInfo) bool { return !selected[w.AnchorBranch] })
	}
	graph := eng.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	c, err := git.NewWorktreeComparison(eng.RepoRoot())
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	report = &ConflictReport{Conflicts: []Comparison{}, Unknown: map[string]string{}}
	checkouts := make([]checkout, len(managed))
	for i, wt := range managed {
		w := &checkouts[i]
		w.name, w.path = wt.DisplayName(), wt.Path
		if selector == w.name || selector == wt.AnchorBranch {
			report.Worktree = w.name
		}
		w.session = session.Read(w.path)
		if w.session != nil && w.session.State == session.Archived {
			report.Unknown[w.name] = "archived checkout"
			continue
		}
		if reason := w.capture(ctx, c, graph, wt.AnchorBranch); reason != "" {
			report.Unknown[w.name] = reason
		}
	}
	if selector != "" && report.Worktree == "" {
		return nil, fmt.Errorf("no managed worktree found for %s", selector)
	}
	var pairs []Comparison
	for i, left := range checkouts {
		for _, right := range checkouts[i+1:] {
			a, b := left, right
			if selector != "" {
				if b.name == report.Worktree {
					a, b = b, a
				}
				if a.name != report.Worktree {
					continue
				}
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			pair := Comparison{
				With: a.name, WithBranch: a.state.Branch, WithSession: a.session,
				Worktree: b.name, Branch: b.state.Branch, Session: b.session,
				Files: []SharedFile{}, Kind: independent,
			}
			if report.Unknown[a.name] == "" && report.Unknown[b.name] == "" {
				pair.compare(ctx, c, a.layers, b.layers)
			}
			pairs = append(pairs, pair)
		}
	}
	// Re-read after all merges. Never publish a clean result for a moving input.
	for _, w := range checkouts {
		if report.Unknown[w.name] != "" {
			continue
		}
		if now, err := c.Capture(ctx, w.path); err != nil || now != w.state {
			report.Unknown[w.name] = "checkout changed during analysis"
		}
	}
	for _, pair := range pairs {
		if report.Unknown[pair.With] != "" || report.Unknown[pair.Worktree] != "" {
			pair.Kind, pair.Files, pair.Reason = unknown, []SharedFile{}, "unavailable or changing checkout"
		}
		if pair.Kind == independent {
			report.Independent++
			continue
		}
		report.Conflicts = append(report.Conflicts, pair)
	}
	return report, ctx.Err()
}

func (p *Comparison) compare(ctx context.Context, c *git.WorktreeComparison, left, right []git.ComparisonLayer) {
	kinds := map[string]string{}
	for _, a := range left {
		for _, b := range right {
			paths, err := c.SharedPaths(ctx, a, b)
			if err != nil {
				p.Kind, p.Reason = unknown, "could not compare histories"
				return
			}
			if len(paths) == 0 && !a.MayRenameDirectory && !b.MayRenameDirectory {
				continue
			}
			conflicts, err := c.MergeConflicts(ctx, a.Commit, b.Commit)
			if err != nil {
				p.Kind, p.Reason = unknown, "git merge-tree could not determine compatibility"
				return
			}
			for _, path := range paths {
				if kinds[path] == "" {
					kinds[path] = overlap
				}
			}
			for _, path := range conflicts {
				kinds[path] = conflict
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(kinds)) {
		if p.Kind != conflict {
			p.Kind = kinds[path]
		}
		p.Files = append(p.Files, SharedFile{Path: path, Kind: kinds[path]})
	}
}

func (r *ConflictReport) Print(out output.Output) {
	paths := map[string]bool{}
	count := 0
	for _, p := range r.Conflicts {
		out.Println(fmt.Sprintf("%s ↔ %s", p.With, p.Worktree))
		if p.WithSession != nil {
			out.Println(fmt.Sprintf("  %s  %q %s", p.With, p.WithSession.Tool, p.WithSession.State))
		}
		if p.Session != nil {
			out.Println(fmt.Sprintf("  %s  %q %s", p.Worktree, p.Session.Tool, p.Session.State))
		}
		if p.Reason != "" {
			out.Println("  UNKNOWN   " + p.Reason)
		}
		for _, f := range p.Files {
			paths[f.Path] = true
			if f.Kind == conflict {
				count++
			}
			name := strconv.Quote(f.Path)
			out.Println(fmt.Sprintf("  %-9s %s", strings.ToUpper(f.Kind), name[1:len(name)-1]))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Unknown)) {
		out.Println("UNKNOWN   " + name + " — " + r.Unknown[name])
	}
	out.Println(fmt.Sprintf("Shared paths: %d  Potential merge conflicts: %d  Independent pairs: %d", len(paths), count, r.Independent))
}
