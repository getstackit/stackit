package worktree

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/getstackit/stackit/internal/worktree/session"
)

const completed = "completed"

type WaitReport struct {
	Scope     string          `json:"scope"`
	Status    string          `json:"status"`
	Worktrees []Entry         `json:"worktrees"`
	Attention []string        `json:"needs_attention"`
	Conflicts *ConflictReport `json:"conflicts,omitempty"`
}

func (r *WaitReport) ExitCode() int {
	switch r.Status {
	case completed:
		return 0
	case "attention":
		return 1
	default:
		return 2
	}
}

// Wait snapshots membership once. Poll only local process records while the
// workers run. Refresh branch metadata and checkout status at the end.
func Wait(ctx context.Context, deps Deps, scope string, timeout time.Duration, compare bool) (*WaitReport, error) {
	if scope == "" || timeout < 0 {
		return nil, errors.New("provide a scope and a nonnegative timeout")
	}
	g, err := deps.Engine.ListManagedWorktrees(ctx)
	if err != nil {
		return nil, err
	}
	var members []Entry
	for _, wt := range g {
		if deps.Engine.GetBranch(wt.AnchorBranch).Scope().String() != scope {
			continue
		}
		if s := session.Read(wt.Path); s != nil && s.State != session.Archived {
			members = append(members, Entry{Path: wt.Path, AnchorBranch: wt.AnchorBranch, Name: wt.Name, Session: s})
		}
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("no sessions in scope %q", scope)
	}
	watch := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		watch, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	status := completed
poll:
	for {
		active := false
		for _, e := range members {
			s := session.Read(e.Path)
			if s == nil || s.ID != e.Session.ID || s.State == session.Unknown {
				status = unknown
				break poll
			}
			if s.State == session.Starting || s.State == session.Running {
				active = true
			}
		}
		if !active {
			break
		}
		select {
		case <-watch.Done():
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			status = "timeout"
			break poll
		case <-ticker.C:
		}
	}
	if err := deps.Engine.Rebuild(ctx, deps.Engine.Trunk().Name()); err != nil {
		return nil, err
	}
	list, err := ListAction(ctx, deps, ListOptions{})
	if err != nil {
		return nil, err
	}
	report := &WaitReport{Scope: scope, Status: status, Attention: []string{}}
	byAnchor := map[string]Entry{}
	for _, e := range list.Worktrees {
		byAnchor[e.AnchorBranch] = e
	}
	selected := map[string]bool{}
	for _, m := range members {
		e, ok := byAnchor[m.AnchorBranch]
		if !ok || e.Session == nil || e.Session.ID != m.Session.ID || e.Session.State == session.Unknown {
			e = m
			e.Session.State = session.Unknown
			report.Status = unknown
		}
		if e.needsAttention() || !e.Lifecycle.Exists() || e.Lifecycle.NeedsRepair() {
			report.Attention = append(report.Attention, e.displayName())
			if report.Status == completed {
				report.Status = "attention"
			}
		}
		report.Worktrees = append(report.Worktrees, e)
		selected[e.AnchorBranch] = true
	}
	if compare && report.ExitCode() != 2 {
		report.Conflicts, err = compareSelected(ctx, deps.Engine, "", selected)
		if err != nil {
			return nil, err
		}
	}
	return report, nil
}
