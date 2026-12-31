package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/session"
)

type Inspection struct {
	Worktree  Entry           `json:"worktree"`
	Branches  []BranchWork    `json:"branches"`
	Changed   []string        `json:"changed_since_start,omitempty"`
	Staged    []string        `json:"staged,omitempty"`
	Unstaged  []string        `json:"unstaged,omitempty"`
	Untracked []string        `json:"untracked,omitempty"`
	Unmerged  []string        `json:"unmerged,omitempty"`
	Operation string          `json:"operation,omitempty"`
	Next      []string        `json:"next"`
	Note      string          `json:"note,omitempty"`
	Conflicts *ConflictReport `json:"conflicts,omitempty"`
}

type BranchWork struct {
	Name    string   `json:"name"`
	Tip     string   `json:"tip"`
	Commits []string `json:"commits"`
}

func gitOperation(path string) (string, error) {
	for _, op := range []struct{ marker, name string }{
		{"rebase-merge", "rebase"}, {"rebase-apply", "rebase or am"}, {"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"sequencer", "sequencer"}, {"BISECT_LOG", "bisect"}, {"index.lock", "index locked"},
	} {
		if _, err := os.Stat(filepath.Join(git.GetGitDir(path), op.marker)); err == nil {
			return op.name, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

func Inspect(ctx context.Context, deps Deps, selector WorktreeSelector, conflicts bool) (*Inspection, error) {
	e, err := getWorktreeEntry(ctx, deps, selector)
	if err != nil {
		return nil, err
	}
	if !e.Lifecycle.Exists() || e.Lifecycle.NeedsRepair() {
		return nil, fmt.Errorf("cannot inspect %s until registration is healthy", selector)
	}
	if e.Session != nil && e.Session.State == session.Archived {
		return nil, errors.New("restore the archived worktree first")
	}
	path := e.Path.String()
	r := git.NewRunnerWithPath(path, deps.Log)
	i := &Inspection{Worktree: *e, Branches: []BranchWork{}, Next: []string{"stackit wt open " + e.displayName(), "git status"}}
	i.Operation, err = gitOperation(path)
	if err != nil {
		return nil, err
	}
	status, err := r.RunRaw(ctx, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--no-renames", "-uall")
	if err != nil {
		return nil, err
	}
	for record := range strings.SplitSeq(status, "\x00") {
		if record == "" {
			continue
		}
		if len(record) < 4 {
			return nil, errors.New("invalid status record")
		}
		file := record[3:]
		switch record[:2] {
		case "??":
			i.Untracked = append(i.Untracked, file)
		case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
			i.Unmerged = append(i.Unmerged, file)
		default:
			if record[0] != ' ' {
				i.Staged = append(i.Staged, file)
			}
			if record[1] != ' ' {
				i.Unstaged = append(i.Unstaged, file)
			}
		}
	}
	g := deps.Engine.StackSnapshot(ctx, engine.SortStrategyAlphabetical)
	for _, name := range g.Subtree(e.AnchorBranch) {
		if name == e.AnchorBranch {
			continue
		}
		b, _ := g.Branch(name)
		tip, err := deps.Engine.GetBranch(name).Revision(ctx)
		if err != nil {
			return nil, err
		}
		base := b.ParentBranchRevision
		if base == "" {
			return nil, fmt.Errorf("no recorded base for %s", name)
		}
		log, err := r.Run(ctx, "log", "--format=%h %s", base+".."+tip, "--")
		if err != nil {
			return nil, err
		}
		branch := BranchWork{Name: name, Tip: tip, Commits: []string{}}
		if log != "" {
			branch.Commits = strings.Split(log, "\n")
		}
		i.Branches = append(i.Branches, branch)
	}
	if s := e.Session; s != nil && s.StartRevision != "" {
		changed, err := r.RunRaw(ctx, "diff", "--name-only", "--no-ext-diff", "-z", s.StartRevision, "--")
		if err != nil {
			return nil, err
		}
		if changed != "" {
			i.Changed = strings.Split(strings.TrimSuffix(changed, "\x00"), "\x00")
		}
	}
	i.Note, err = session.ReadNote(e.Path)
	if err != nil {
		return nil, err
	}
	if i.Operation == "" && e.Dependency != nil && e.Dependency.NeedsRestack && !e.Lifecycle.IsDirty() {
		i.Next = append(i.Next, "stackit restack")
	}
	if conflicts {
		i.Conflicts, err = Conflicts(ctx, deps.Engine, e.displayName())
		if err != nil {
			return nil, err
		}
	}
	return i, nil
}
