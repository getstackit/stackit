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
// `git commit` would: GIT_EDITOR > core.editor > VISUAL > EDITOR > vi. Unless
// the resolved editor came from the environment, it checks that interactive use
// is allowed (so it doesn't hang in CI / non-interactive contexts).
func Resolve() (string, error) {
	return resolve(term.CheckInteractiveAllowed)
}

// resolve is Resolve with the interactive check injected, so tests can
// exercise the guard without a TTY.
func resolve(checkInteractiveAllowed func() error) (string, error) {
	editor := gitEditor()

	// An editor the caller put in the environment was chosen deliberately
	// (tests and scripts provide non-interactive editor scripts this way).
	// Check the editor git actually picked, not just whether one is set:
	// core.editor outranks VISUAL and EDITOR, and it or the vi fallback can
	// hang without a TTY.
	if !fromEnvironment(editor) {
		if err := checkInteractiveAllowed(); err != nil {
			return "", err
		}
	}
	return editor, nil
}

// gitEditor returns the editor git would use. git var fails only when it
// cannot pick one (e.g. TERM=dumb with no editor configured); keep the
// historical vi default for that case.
func gitEditor() string {
	if output, err := exec.Command("git", "var", "GIT_EDITOR").Output(); err == nil {
		if editor := strings.TrimSpace(string(output)); editor != "" {
			return editor
		}
	}
	return "vi"
}

func fromEnvironment(editor string) bool {
	for _, key := range []string{"GIT_EDITOR", "VISUAL", "EDITOR"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" && value == editor {
			return true
		}
	}
	return false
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
