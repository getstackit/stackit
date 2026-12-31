package merge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/pr"
)

type lockSnapshot struct {
	remote map[string]string
	local  map[string]string
}

func (e *External) snapshot(ctx context.Context, p pr.Preparation) (lockSnapshot, error) {
	names := make([]string, 1, 1+len(p.Members))
	names[0] = git.MetadataRefName(p.UtilityBranch())
	for _, m := range p.Members {
		names = append(names, git.MetadataRefName(m.Branch))
	}
	remote, err := e.refs(ctx, names...)
	if err != nil {
		return lockSnapshot{}, err
	}
	var fetch []string
	for _, name := range names {
		if remote[name] != "" {
			fetch = append(fetch, name)
		}
	}
	if err = e.fetch(ctx, fetch...); err != nil {
		return lockSnapshot{}, err
	}
	raw, err := e.git.Run(ctx, append([]string{"for-each-ref", "--format=%(objectname) %(refname)"}, names...)...)
	if err != nil {
		return lockSnapshot{}, err
	}
	local := map[string]string{}
	for line := range strings.SplitSeq(raw, "\n") {
		if sha, name, ok := strings.Cut(line, " "); ok {
			local[name] = sha
		}
	}
	return lockSnapshot{remote, local}, nil
}

func (e *External) metadata(ctx context.Context, sha string) (*git.Meta, error) {
	if sha == "" {
		return nil, nil
	}
	data, err := e.git.Run(ctx, "cat-file", "blob", sha)
	if err != nil {
		return nil, err
	}
	meta := git.NewMeta()
	if err = json.Unmarshal([]byte(data), meta); err != nil {
		return nil, err
	}
	return meta, nil
}

func memberLock(meta *git.Meta, m pr.Member, owner string, release bool) (*git.Meta, error) {
	info := meta.GetPrInfo()
	association := ""
	if info != nil && info.MergeBranch != nil {
		association = *info.MergeBranch
	}
	if release {
		if association != owner {
			return meta, nil
		}
		info.MergeBranch = nil
		if meta.GetLockReason() == git.LockReasonConsolidating {
			meta = meta.WithLockReason(git.LockReasonNone)
		}
		return meta.WithPrInfo(info), nil
	}
	if info == nil || info.Number == nil || *info.Number != m.PR {
		return nil, fmt.Errorf("sync PR metadata for %s before preparing", m.Branch)
	}
	if (association != "" && association != owner) || (meta.GetLockReason().IsLocked() && (association != owner || meta.GetLockReason() != git.LockReasonConsolidating)) {
		return nil, fmt.Errorf("%s is locked or associated with %s; withdraw and abort any previous preparation first", m.Branch, association)
	}
	info.MergeBranch = &owner
	return meta.WithPrInfo(info).WithLockReason(git.LockReasonConsolidating), nil
}

type lockEdits struct {
	remote, local map[string]*git.Meta
}

func (e *External) editLocks(ctx context.Context, s lockSnapshot, p pr.Preparation, release bool) (lockEdits, error) {
	edits := lockEdits{map[string]*git.Meta{}, map[string]*git.Meta{}}
	for _, m := range p.Members {
		ref := git.MetadataRefName(m.Branch)
		local, err := e.metadata(ctx, s.local[ref])
		if err != nil {
			return edits, err
		}
		remote, err := e.metadata(ctx, s.remote[ref])
		if err != nil {
			return edits, err
		}
		if !release && remote == nil {
			remote = local
		}
		for _, side := range []struct {
			meta    *git.Meta
			changes map[string]*git.Meta
		}{{remote, edits.remote}, {local, edits.local}} {
			if side.meta == nil && release {
				continue
			}
			if old := e.Result.Previous; old != nil && !release && side.meta.GetLockReason() == git.LockReasonConsolidating {
				side.meta, err = memberLock(side.meta, m, old.Branch, true)
				if err != nil {
					return edits, err
				}
			}
			next, err := memberLock(side.meta, m, p.UtilityBranch(), release)
			if err != nil {
				return edits, err
			}
			if next != side.meta {
				side.changes[ref] = next
			}
		}
	}
	return edits, nil
}

// applyLocks publishes the create-only head and metadata in one transaction.
// A rejected lease prevents overlapping stacks from claiming the same PR.
// Local locks use independent CAS so a concurrent user edit is never erased.
func (e *External) applyLocks(ctx context.Context, s lockSnapshot, edits lockEdits, create *Candidate) error {
	args := []string{"push", "--atomic", "--no-verify", "--no-follow-tags"}
	var specs []string
	published := map[string]string{}
	add := func(ref, old, sha string) {
		args = append(args, "--force-with-lease="+ref+":"+old)
		specs = append(specs, sha+":"+ref)
	}
	if create != nil {
		if create.Branch == e.Result.Base.Branch {
			return errors.New("utility branch collides with trunk")
		}
		add(headRef(create.Branch), "", create.SHA)
	}
	var updates []git.RefUpdate
	for _, side := range []struct {
		changes map[string]*git.Meta
		local   bool
	}{{edits.remote, false}, {edits.local, true}} {
		for ref, meta := range side.changes {
			data, err := json.Marshal(meta)
			if err != nil {
				return err
			}
			sha, err := git.One(e.git.CreateBlobs(ctx, string(data)))
			if err != nil {
				return err
			}
			if side.local {
				if sha != s.local[ref] {
					updates = append(updates, git.RefUpdate{RefName: ref, OldSHA: s.local[ref], NewSHA: sha, MustNotExist: s.local[ref] == ""})
				}
			} else if sha != s.remote[ref] {
				add(ref, s.remote[ref], sha)
				published[ref] = sha
			}
		}
	}
	if len(specs) > 0 {
		if _, err := e.git.Run(ctx, append(append(args, e.remote), specs...)...); err != nil {
			return fmt.Errorf("atomic publication failed; retry to reconcile: %w", err)
		}
	}
	maps.Copy(s.remote, published)
	return e.git.UpdateRefs(ctx, updates, "stackit external consolidation")
}
