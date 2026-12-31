package session

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/getstackit/stackit/internal/git"
)

func notePath(path git.WorktreePath) string {
	return filepath.Join(git.GetGitDir(path.String()), "stackit-handoff")
}

func ReadNote(path git.WorktreePath) (string, error) {
	data, err := os.ReadFile(notePath(path))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// Keep opt-in notes separate from the launcher-owned session record so
// collecting a child's exit cannot overwrite a note it just wrote.
func WriteNote(path git.WorktreePath, note string) error {
	dest := notePath(path)
	f, err := os.CreateTemp(filepath.Dir(dest), "handoff-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(note)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), dest)
}
