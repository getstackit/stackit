// Package editor opens the user's configured text editor on a temporary file
// and returns the edited content. It is intentionally separate from internal/tui
// so that callers needing only an editor (not a Bubble Tea UI) don't depend on
// the heavier TUI package.
package editor

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/getstackit/stackit/internal/term"
)

// Resolve returns the user's preferred editor command.
//
// It asks git (`git var GIT_EDITOR`) so stackit opens the same editor
// `git commit` would: GIT_EDITOR > core.editor > VISUAL > EDITOR > vi. When no
// editor is set in the environment, it first checks that interactive use is
// allowed (so it doesn't hang in CI / non-interactive contexts).
func Resolve() (string, error) {
	// An editor in the environment means the caller chose one deliberately
	// (tests provide non-interactive editor scripts this way). Otherwise we
	// would fall through to core.editor or vi, which can hang without a TTY.
	if !editorInEnvironment() {
		if err := term.CheckInteractiveAllowed(); err != nil {
			return "", err
		}
	}

	// git var fails only when it cannot pick an editor (e.g. TERM=dumb with
	// no editor configured); keep the historical vi default for that case.
	output, err := exec.Command("git", "var", "GIT_EDITOR").Output()
	if err != nil {
		return "vi", nil
	}
	if editor := strings.TrimSpace(string(output)); editor != "" {
		return editor, nil
	}
	return "vi", nil
}

func editorInEnvironment() bool {
	return os.Getenv("GIT_EDITOR") != "" || os.Getenv("VISUAL") != "" || os.Getenv("EDITOR") != ""
}

// Open opens the user's preferred editor (see Resolve) with the given initial
// content and returns the edited content, or an error.
func Open(initialContent, filenamePattern string) (string, error) {
	editor, err := Resolve()
	if err != nil {
		return "", err
	}

	// Create temporary file.
	tmpFile, err := os.CreateTemp("", filenamePattern)
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmpFile.Name()) }()

	// Write initial content.
	if _, err := tmpFile.WriteString(initialContent); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("failed to close temp file: %w", err)
	}

	// Open editor.
	cmd, err := Command(editor, tmpFile.Name())
	if err != nil {
		return "", fmt.Errorf("failed to build editor command: %w", err)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("editor exited with error: %w", err)
	}

	// Read edited content.
	content, err := os.ReadFile(tmpFile.Name())
	if err != nil {
		return "", fmt.Errorf("failed to read edited file: %w", err)
	}

	return string(content), nil
}
