package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

// ErrAbortBranchTipChanged means rollback would overwrite an unrecorded tip.
var ErrAbortBranchTipChanged = errors.New("its tip changed since abort began or the command stopped for a conflict")

type snapshotPlan struct {
	updates []git.RefUpdate
	refresh git.RestackMoves
}

// checkAbortBranchTips checks the old values that the ref transaction itself
// will use. Replanning a retry must not acquire leases for new commits or refs.
func (p *snapshotPlan) checkAbortBranchTips(tips map[string]string) error {
	for _, update := range p.updates {
		name, ok := strings.CutPrefix(update.RefName, git.BranchRefPrefix)
		if !ok || update.VerifyOnly {
			continue
		}
		if tip, recorded := tips[update.RefName]; !recorded || tip != update.OldSHA {
			return fmt.Errorf("cannot restore %s: %w", name, ErrAbortBranchTipChanged)
		}
	}
	return nil
}

// snapshotUpdates runs under e.mu. Compare actual refs, not the engine cache.
// Omitting unchanged refs also keeps a sibling commit made after inspection
// out of the transaction. Lease each changed ref against that same inspection.
func (e *engineImpl) snapshotUpdates(ctx context.Context, snapshot *Snapshot, moves git.RestackMoves, branchTips map[string]string) (*snapshotPlan, error) {
	heads, err := e.git.ListRefs(ctx, git.BranchRefPrefix)
	if err != nil {
		return nil, err
	}
	current, err := e.metadata.ListMetadata(ctx)
	if err != nil {
		return nil, err
	}
	var updates []git.RefUpdate
	touched := map[string]bool{snapshot.CurrentBranch: true}
	compare := func(name, ref, oldSHA, newSHA string) {
		if oldSHA == newSHA {
			return
		}
		touched[name] = true
		updates = append(updates, git.RefUpdate{
			RefName: ref, OldSHA: oldSHA, NewSHA: newSHA,
			MustNotExist: oldSHA == "", IsDelete: newSHA == "",
		})
	}
	// Explicit undo restores the whole snapshot. Abort only owns changes
	// through its conflict checkpoint. Leave unrelated Git branch creations
	// and deletions alone, including both halves of a rename.
	unrelated := func(name string) bool {
		return branchTips != nil && name != e.trunk && name != snapshot.CurrentBranch &&
			current[name] == "" && snapshot.MetadataSHAs[name] == ""
	}
	for ref, sha := range heads {
		name := strings.TrimPrefix(ref, git.BranchRefPrefix)
		if _, ok := snapshot.BranchSHAs[name]; !ok && name != e.trunk {
			if _, recorded := branchTips[ref]; !recorded && unrelated(name) {
				continue
			}
			compare(name, ref, sha, "")
		}
	}
	for name, sha := range snapshot.BranchSHAs {
		ref := git.BranchRefName(name)
		if tip := branchTips[ref]; heads[ref] == "" && tip != "" {
			if tip == sha && unrelated(name) {
				continue
			}
			return nil, fmt.Errorf("branch %s was deleted after the conflict began. To restore it, recreate it at %s and retry 'stackit abort'", name, tip)
		}
		compare(name, ref, heads[ref], sha)
	}
	for name, sha := range current {
		if _, ok := snapshot.MetadataSHAs[name]; !ok {
			compare(name, git.MetadataRefName(name), sha, "")
		}
	}
	for name, sha := range snapshot.MetadataSHAs {
		compare(name, git.MetadataRefName(name), current[name], sha)
	}
	// Only reverse a publication whose two endpoints match the snapshot
	// and live refs. Never grant this exception to ordinary undo, to a
	// deletion, or to the branch we need to check out here.
	verified := make(git.RestackMoves)
	for name, move := range moves {
		if !touched[name] || name == snapshot.CurrentBranch || move.Before == "" || move.After == "" ||
			move.Before != snapshot.BranchSHAs[name] || move.MetadataBefore != snapshot.MetadataSHAs[name] {
			continue
		}
		if heads[git.BranchRefName(name)] != move.After {
			return nil, fmt.Errorf("cannot restore %s: %w", name, ErrAbortBranchTipChanged)
		}
		if current[name] != move.MetadataAfter {
			return nil, fmt.Errorf("cannot restore %s: its metadata changed after restack. Inspect the branch with 'stackit info %s' before recovering it manually", name, name)
		}
		verified[name] = move
	}
	leases := make(map[string]string)
	refresh := make(git.RestackMoves)
	if err := e.checkSnapshotOwners(ctx, touched, leases, verified, refresh, current, snapshot.MetadataSHAs); err != nil {
		return nil, err
	}
	leaseRefExclusions(leases, git.MetadataRefPrefix, current)
	// Changed metadata already has a lease. Git rejects two operations
	// on the same ref in one transaction.
	for _, update := range updates {
		delete(leases, update.RefName)
	}
	for ref, sha := range leases {
		updates = append(updates, git.RefUpdate{RefName: ref, OldSHA: sha, VerifyOnly: true})
	}
	return &snapshotPlan{updates: updates, refresh: refresh}, nil
}

func (e *engineImpl) checkSnapshotOwners(ctx context.Context, touched map[string]bool, leases map[string]string, verified, refresh git.RestackMoves, current, saved MetadataSHAMap) error {
	checkouts, err := e.git.ListWorktrees(ctx)
	if err != nil {
		return err
	}
	for name, move := range verified {
		if move.Held == nil {
			continue
		}
		path := checkouts.PathForBranch(name)
		if path == "" || path != move.Held.Path {
			return fmt.Errorf("cannot restore %s: its checkout changed after continue", name)
		}
		now, err := git.InspectHeldCheckout(ctx, path, name, move.After)
		if err != nil {
			return fmt.Errorf("cannot verify held checkout of %s: %w", name, err)
		}
		if *now != *move.Held {
			return fmt.Errorf("cannot restore %s: the index or tracked files in %s changed after continue", name, path)
		}
	}
	local, err := git.CanonicalWorktreePath(e.worktreeRoot())
	if err != nil {
		return err
	}
	// Git lists the main checkout first, sometimes under its administrative
	// directory (submodules and --separate-git-dir). Only the main checkout
	// uses the common directory as its own Git directory.
	common := git.GetGitCommonDir(e.repoRoot)
	main := git.GetGitDir(e.repoRoot) == common
	for i, wt := range checkouts {
		path, err := git.CanonicalWorktreePath(wt.Path)
		if err != nil {
			return err
		}
		isLocal := path == local
		if i == 0 {
			isLocal = main
		}
		if isLocal {
			continue
		}
		dir := common
		if i != 0 {
			dir = git.GetGitDir(path.String())
		}
		reserved, err := git.WorktreeOperationBranches(dir)
		if err != nil {
			return fmt.Errorf("cannot inspect Git operations in %s: %w", path, err)
		}
		for _, branch := range reserved {
			if touched[branch] {
				return fmt.Errorf("cannot restore %s: in use by a rebase or bisect in another worktree at %s. Choose a snapshot that preserves that branch or undo the local change manually", branch, path)
			}
		}
		if wt.Branch == "" || !touched[wt.Branch] {
			continue
		}
		move, ok := verified[wt.Branch]
		if move.Held != nil && move.Held.Path == wt.Path && !wt.Prunable {
			// The index still belongs to the original tip. Undo the ref
			// publication alone, preserving both layers of local edits.
			continue
		}
		if !ok || move.Path != wt.Path || wt.Prunable {
			return fmt.Errorf("cannot restore %s: checked out in another worktree at %s. Choose a snapshot that preserves that checkout or undo the local change manually", wt.Branch, path)
		}
		if reason := e.git.WorktreeResetBlocker(ctx, path, move.Before); reason != "" {
			return fmt.Errorf("cannot restore %s: worktree %s %s. Save your work there and retry 'stackit abort'", wt.Branch, path, reason)
		}
		if move.Before != move.After {
			refresh[wt.Branch] = move
		}
	}

	owners, err := e.WorktreeOwnershipByStackRoot(ctx)
	if err != nil {
		return err
	}
	// A sibling may have switched branches. Check descendants in both graphs
	// so a delete or a restore cannot cross the ownership boundary either way.
	for _, graph := range []MetadataSHAMap{current, saved} {
		// An allowed branch must not exempt a sibling with the same ancestor.
		visited := map[bool]map[string]bool{true: {}, false: {}}
		for name := range touched {
			_, allowed := verified[name]
			seen := visited[allowed]
			for branch := name; branch != "" && !seen[branch]; {
				seen[branch] = true
				// Both walks depend on the current registration, including
				// its absence. A missing parent can also gain metadata.
				leases[git.WorktreeRefName(branch)] = owners[branch].RegistrationSHA
				leases[git.MetadataRefName(branch)] = current[branch]
				if owner, ok := owners[branch]; ok {
					if owner.Err != nil {
						return owner.Err
					}
					path, err := git.CanonicalWorktreePath(owner.Worktree.Path)
					if err != nil {
						return err
					}
					if path != local && !allowed {
						return fmt.Errorf("cannot restore %s: belongs to another worktree at %s. Choose a snapshot that preserves its stack or undo the local change manually", name, path)
					}
					break
				}
				sha := graph[branch]
				if sha == "" {
					break
				}
				content, err := git.ObjectContent(e.git.ReadObjects(ctx, sha))
				if err != nil {
					return fmt.Errorf("cannot read ownership of %s: %w", branch, err)
				}
				var meta git.Meta
				if err := json.Unmarshal([]byte(content), &meta); err != nil {
					return fmt.Errorf("cannot inspect ownership of %s: %w", branch, err)
				}
				if meta.GetBranchType() == git.BranchTypeWorktreeAnchor {
					return fmt.Errorf("cannot restore %s: worktree anchor %s has no registration. Choose a snapshot from after removal or detach, or undo the local change manually", name, branch)
				}
				parent := meta.GetParentBranchName()
				if parent == nil {
					break
				}
				branch = *parent
			}
		}
	}
	registrations := make(map[string]string, len(owners))
	for branch, owner := range owners {
		if owner.RegistrationSHA != "" {
			registrations[branch] = owner.RegistrationSHA
		}
	}
	leaseRefExclusions(leases, git.WorktreeRefPrefix, registrations)
	return nil
}

// Git cannot lock a missing ref whose prefix or descendant already exists.
// Verify the existing ref instead. Holding its lock also keeps the missing
// name unavailable, including when a rename left metadata at the old name.
func leaseRefExclusions(leases map[string]string, prefix string, existing map[string]string) {
	names := slices.Sorted(maps.Keys(existing))
	for ref, sha := range leases {
		name, ok := strings.CutPrefix(ref, prefix)
		if !ok || sha != "" {
			continue
		}
		if blocker := conflictingRef(name, existing, names); blocker != "" {
			delete(leases, ref)
			leases[prefix+blocker] = existing[blocker]
		}
	}
}

func conflictingRef(name string, existing map[string]string, names []string) string {
	for i := strings.LastIndexByte(name, '/'); i >= 0; i = strings.LastIndexByte(name[:i], '/') {
		if existing[name[:i]] != "" {
			return name[:i]
		}
	}
	subdir := name + "/"
	i, _ := slices.BinarySearch(names, subdir)
	if i < len(names) && strings.HasPrefix(names[i], subdir) {
		return names[i]
	}
	return ""
}

// prefixRename recognizes only the inverse of a recorded rename. Git's files
// backend cannot create a ref and delete its directory prefix (or vice versa)
// in one update-ref transaction. Let branch -m move HEAD and the reflog,
// then lease the destination against the inspected source in the transaction.
func (p *snapshotPlan) prefixRename(snapshot *Snapshot) (string, bool) {
	if snapshot.Command != "rename" || len(snapshot.Args) == 0 || snapshot.CurrentBranch == "" {
		return "", false
	}
	from, to := snapshot.Args[0], snapshot.CurrentBranch
	if !strings.HasPrefix(from, to+"/") && !strings.HasPrefix(to, from+"/") {
		return "", false
	}
	source, dest := git.BranchRefName(from), git.BranchRefName(to)
	remove, create := -1, -1
	for i, u := range p.updates {
		switch {
		case u.IsDelete && u.RefName == source:
			remove = i
		case u.IsDelete && (strings.HasPrefix(u.RefName, dest+"/") || strings.HasPrefix(dest, u.RefName+"/")):
			// Another branch would also block the destination of branch -m.
			return "", false
		case u.MustNotExist && u.RefName == dest:
			create = i
		}
	}
	if remove < 0 || create < 0 {
		return "", false
	}
	p.updates[create].MustNotExist = false
	p.updates[create].OldSHA = p.updates[remove].OldSHA
	p.updates = slices.Delete(p.updates, remove, remove+1)
	return from, true
}
