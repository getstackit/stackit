package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getstackit/stackit/internal/git"
)

const undoBackupRefPrefix = "refs/stackit/undo-backup/"

// Git cannot prepare a transaction that creates a ref alongside deletion
// of its prefix or descendants. Make room by moving only those deletions
// into temporary refs, preserving their accepted versions for rollback.
func (e *engineImpl) updateSnapshotRefs(ctx context.Context, updates []git.RefUpdate, message string) error {
	creates := make(map[string]string)
	for _, update := range updates {
		if update.MustNotExist {
			creates[update.RefName] = update.NewSHA
		}
	}
	createNames := slices.Sorted(maps.Keys(creates))
	blockers := make(map[string]string)
	for _, update := range updates {
		if update.IsDelete && conflictingRef(update.RefName, creates, createNames) != "" {
			blockers[update.RefName] = update.OldSHA
		}
	}
	var backupPrefix string
	if len(blockers) > 0 {
		backupPrefix = undoBackupRefPrefix + rand.Text() + "/"
	}
	blockerNames := slices.Sorted(maps.Keys(blockers))
	var park, publish, rollback []git.RefUpdate
	for _, update := range updates {
		if old, blocked := blockers[update.RefName]; blocked {
			backup := backupPrefix + strings.TrimPrefix(update.RefName, "refs/")
			dropBackup := git.RefUpdate{RefName: backup, OldSHA: old, IsDelete: true}
			park = append(park, update, git.RefUpdate{RefName: backup, NewSHA: old, MustNotExist: true})
			publish = append(publish, dropBackup)
			rollback = append(rollback, dropBackup, git.RefUpdate{RefName: update.RefName, NewSHA: old, MustNotExist: true})
			continue
		}

		// Creating the ref proves that neither its prefixes nor its
		// descendants exist. Git cannot separately verify those absences
		// while creating the ref.
		if !update.VerifyOnly || update.OldSHA != "" || conflictingRef(update.RefName, creates, createNames) == "" {
			publish = append(publish, update)
		}
		// Keep every ownership lease for both phases. This includes
		// metadata versions enforced by writes in the second phase.
		// A blocker leased by a delete already proves the new name absent.
		if len(blockers) == 0 || (update.MustNotExist && conflictingRef(update.RefName, blockers, blockerNames) != "") {
			continue
		}
		park = append(park, git.RefUpdate{RefName: update.RefName, OldSHA: update.OldSHA, VerifyOnly: true})
	}

	if len(blockers) == 0 {
		return e.git.UpdateRefs(ctx, publish, message)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Once Git moves the blockers, finish publishing or rolling back even
	// if the user cancels. The backup refs still protect an interrupted undo.
	ctx = context.WithoutCancel(ctx)
	if err := e.git.UpdateRefs(ctx, park, "stackit undo: temporarily move conflicting refs"); err != nil {
		return err
	}
	if err := e.git.UpdateRefs(ctx, publish, message); err != nil {
		if rollbackErr := e.git.UpdateRefs(ctx, rollback, "stackit undo: return conflicting refs"); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("could not put back the original ref names: %w. To find their saved values, run 'git for-each-ref %s'", rollbackErr, backupPrefix))
		}
		return err
	}
	return nil
}
