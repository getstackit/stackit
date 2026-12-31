package session

import (
	"crypto/rand"
	"errors"
	"path/filepath"
	"time"

	"github.com/getstackit/stackit/internal/git"
)

type ClaimOptions struct {
	PID                          int
	Tool, Task, Branch, Revision string
	Renew, Release               string
}

// Claim binds the checkout to an existing process without touching Git state.
func Claim(path git.WorktreePath, opts ClaimOptions) (*Record, error) {
	var result Record
	err := WithCheckoutLock(path, func() error {
		old := Read(path)
		if opts.Renew != "" || opts.Release != "" {
			id := opts.Renew
			if id == "" {
				id = opts.Release
			}
			if old == nil || old.ID != id || !old.External || old.State != Running || old.PID != opts.PID {
				return errors.New("external session or process no longer matches")
			}
			result = *old
			if opts.Release != "" {
				result.State = Exited
				result.ExitCode = new(int)
				result.EndedAt = new(time.Now().UTC())
			}
		} else {
			if reason := old.RemovalBlocker(); reason != "" {
				return errors.New(reason)
			}
			start, err := processStart(opts.PID)
			if err != nil || start <= 0 {
				return errors.New("cannot verify owner process")
			}
			result = Record{ID: rand.Text(), State: Running, Tool: filepath.Base(opts.Tool), External: true, PID: opts.PID, ProcessStartMS: start, StartedAt: time.Now().UTC(), StartRevision: opts.Revision, StartBranch: opts.Branch, Task: opts.Task}
			if old != nil {
				result.PreviousID, result.PreviousTool = old.ID, old.Tool
				if result.Task == "" {
					result.Task = old.Task
				}
			}
		}
		w := Writer{path: filename(path), record: result}
		if err := w.write(); err != nil {
			return err
		}
		result = w.record
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
