// Package session tracks worktree setup and foreground commands.
package session

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/worktree/archive"
)

type State string

const (
	Archived    State = "archived"
	Starting    State = "starting"
	Running     State = "running"
	Exited      State = "exited"
	Interrupted State = "interrupted"
	Failed      State = "failed_to_start"
	Unknown     State = "unknown"
)

// Record describes a process, independently of the state of its checkout.
// During setup the PID identifies the launcher. Once started, track the child
// directly so that a surviving child remains visible if the launcher dies.
type Record struct {
	PreviousID     string     `json:"previous_id,omitempty"`
	PreviousTool   string     `json:"previous_tool,omitempty"`
	LastActivity   time.Time  `json:"last_activity,omitzero"`
	External       bool       `json:"external,omitempty"`
	StartRevision  string     `json:"start_revision,omitempty"`
	StartBranch    string     `json:"start_branch,omitempty"`
	Task           string     `json:"task,omitempty"`
	ID             string     `json:"id,omitempty"`
	Tool           string     `json:"tool,omitempty"`
	State          State      `json:"state"`
	StartedAt      time.Time  `json:"started_at,omitzero"`
	PID            int        `json:"pid,omitempty"`
	ProcessStartMS int64      `json:"process_start_ms,omitempty"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	ExitCode       *int       `json:"exit_code,omitempty"`
}

// Git owns the lifetime of this directory under <common-dir>/worktrees/.
// A new checkout at the same path gets its own record.
func filename(path git.WorktreePath) string {
	return filepath.Join(git.GetGitDir(path.String()), "stackit-session.json")
}

type Writer struct {
	path   string
	record Record
}

// Begin reserves the checkout before its managed registration becomes visible.
func Begin(path git.WorktreePath, tool string) (*Writer, error) {
	return BeginTask(path, tool, "", "", "")
}

func BeginTask(path git.WorktreePath, tool, branch, revision, task string) (*Writer, error) {
	w := &Writer{path: filename(path), record: Record{StartRevision: revision, StartBranch: branch, Task: task,
		ID: rand.Text(), Tool: filepath.Base(tool), StartedAt: time.Now().UTC(),
	}}
	if err := w.track(Starting, os.Getpid()); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) Started(child *os.Process) error {
	return w.track(Running, child.Pid)
}

// ReserveSetup protects a checkout during setup. Release removes its temporary
// session record once setup has finished.
func ReserveSetup(path git.WorktreePath, tool string) (release func() error, err error) {
	w, err := Begin(path, tool)
	if err != nil {
		return nil, err
	}
	return func() error {
		return w.update(func() error { return os.Remove(w.path) })
	}, nil
}

func (w *Writer) track(state State, pid int) error {
	w.record.State = state
	w.record.PID = pid
	// A short-lived command may already be gone. Never substitute the
	// launcher's identity or infer that a PID alone means it is still alive.
	w.record.ProcessStartMS, _ = processStart(pid)
	return w.save()
}

// Finish records a collected exit status. A nil result means Start failed.
func (w *Writer) Finish(result *os.ProcessState) error {
	now := time.Now().UTC()
	w.record.EndedAt = &now
	switch {
	case result == nil:
		w.record.State = Failed
		w.record.PID, w.record.ProcessStartMS = 0, 0
	case result.ExitCode() < 0:
		w.record.State = Interrupted
	default:
		w.record.State = Exited
		code := result.ExitCode()
		w.record.ExitCode = &code
	}
	return w.save()
}

func (w *Writer) save() error {
	return w.update(w.write)
}

func (w *Writer) update(fn func() error) error {
	return WithLock(filepath.Dir(w.path), func() error {
		data, err := os.ReadFile(w.path)
		if err == nil {
			var current Record
			if json.Unmarshal(data, &current) != nil || current.ID != w.record.ID {
				return errors.New("worktree session has changed")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return fn()
	})
}

func (w *Writer) write() error {
	w.record.LastActivity = time.Now().UTC()
	f, err := os.CreateTemp(filepath.Dir(w.path), "stackit-session-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	writeErr := json.NewEncoder(f).Encode(w.record)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), w.path)
}

// Read distinguishes a checkout without a session (nil) from a record
// whose owner cannot be verified. Reading never updates the record.
func Read(path git.WorktreePath) *Record {
	if archive.Exists(path) {
		return &Record{State: Archived}
	}
	data, err := os.ReadFile(filename(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var r Record
	if err != nil || json.Unmarshal(data, &r) != nil || r.ID == "" || r.Tool == "" || r.StartedAt.IsZero() {
		return &Record{State: Unknown}
	}
	switch r.State {
	case Starting, Running:
		start, err := processStart(r.PID)
		switch {
		case errors.Is(err, process.ErrorProcessNotRunning):
			r.State = Interrupted
		case err != nil || start <= 0 || r.ProcessStartMS <= 0:
			r.State = Unknown
		case start != r.ProcessStartMS:
			r.State = Interrupted
		}
	case Exited, Interrupted, Failed:
		if r.EndedAt == nil || (r.State == Exited && r.ExitCode == nil) {
			r.State = Unknown
		}
	default:
		r.State = Unknown
	}
	return &r
}

func processStart(pid int) (int64, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, errors.New("invalid process ID")
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0, err
	}
	// An orphaned Linux process may linger in /proc until it is reaped.
	if runtime.GOOS == "linux" {
		if status, err := p.Status(); err == nil && slices.Contains(status, process.Zombie) {
			return 0, process.ErrorProcessNotRunning
		}
	}
	return p.CreateTime()
}

// RemovalBlocker applies even to forced removal. --force only opts in to
// discarding changes, never to deleting a running command's directory.
func (r *Record) RemovalBlocker() string {
	if r == nil {
		return ""
	}
	switch r.State {
	case Starting, Running:
		return fmt.Sprintf("active worktree session %q (PID %d)", r.Tool, r.PID)
	case Archived:
		return "archived worktree, restore it first"
	case Unknown:
		return "cannot verify worktree session"
	}
	return ""
}

// CleanupBlocker also leaves interrupted sessions for explicit review.
func (r *Record) CleanupBlocker() string {
	if r != nil && r.State == Interrupted {
		return "interrupted worktree session"
	}
	return r.RemovalBlocker()
}
