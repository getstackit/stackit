// Package integrations provides functionality for integrating Stackit with external tools and hooks.
package integrations

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
)

// installHook installs a git hook at <hooks dir>/<hookName>, appending the
// marker command to an existing hook file or writing the template if none
// exists yet. displayName is used in log messages (e.g. "Pre-commit").
func installHook(repoRoot, hookName, marker, template, displayName string, out output.Output) error {
	hooksDir := git.GetHooksDir(repoRoot)
	hookPath := filepath.Join(hooksDir, hookName)

	if err := os.MkdirAll(hooksDir, 0750); err != nil {
		return fmt.Errorf("failed to create hooks directory: %w", err)
	}

	content, err := os.ReadFile(hookPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// #nosec G306 - Git hooks need to be executable
		if err := os.WriteFile(hookPath, []byte(template), 0750); err != nil {
			return fmt.Errorf("failed to write %s hook: %w", hookName, err)
		}
		out.Info("Installed Stackit %s hook.", strings.ToLower(displayName))
		return nil
	case err != nil:
		return fmt.Errorf("failed to read existing %s hook: %w", hookName, err)
	case strings.Contains(string(content), marker):
		out.Info("%s hook is already installed.", displayName)
		return nil
	}

	if err := appendToHook(hookPath, marker); err != nil {
		return fmt.Errorf("failed to append to %s hook: %w", hookName, err)
	}
	out.Info("Appended Stackit verification to existing %s hook.", strings.ToLower(displayName))
	return nil
}

// appendToHook appends the marker command to an existing hook file. The Close
// error is returned: on an append, a failed close can mean the write never
// reached disk, and reporting success would leave the hook silently missing.
func appendToHook(hookPath, marker string) (err error) {
	f, err := os.OpenFile(hookPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()

	_, err = fmt.Fprintf(f, "\n# Added by Stackit\n%s\n", marker)
	return err
}

// uninstallHook removes the Stackit marker command from <hooks dir>/<hookName>,
// deleting the file entirely if only a shebang would remain. displayName is
// used in log messages (e.g. "Pre-commit").
func uninstallHook(out output.Output, repoRoot, hookName, marker, displayName string) error {
	hooksDir := git.GetHooksDir(repoRoot)
	hookPath := filepath.Join(hooksDir, hookName)

	content, err := os.ReadFile(hookPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		out.Info("%s hook is not installed.", displayName)
		return nil
	case err != nil:
		return fmt.Errorf("failed to read %s hook: %w", hookName, err)
	}

	lines := strings.Split(string(content), "\n")
	newLines := make([]string, 0, len(lines))
	removed := false

	for i := range lines {
		line := lines[i]
		if strings.Contains(line, marker) {
			removed = true
			// Check if previous line was our comment or if it's the "# Added by Stackit" comment
			if i > 0 && len(newLines) > 0 && (strings.Contains(lines[i-1], "Installed by Stackit") || strings.Contains(lines[i-1], "Added by Stackit")) {
				newLines = newLines[:len(newLines)-1]
			}
			continue
		}
		newLines = append(newLines, line)
	}

	if !removed {
		out.Info("Stackit verification not found in %s hook.", strings.ToLower(displayName))
		return nil
	}

	// Check if only shebang is left or if it's empty
	isOnlyShebang := true
	for _, line := range newLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#!") {
			continue
		}
		isOnlyShebang = false
		break
	}

	if isOnlyShebang {
		if err := os.Remove(hookPath); err != nil {
			return fmt.Errorf("failed to remove %s hook: %w", hookName, err)
		}
		out.Info("Removed Stackit %s hook.", strings.ToLower(displayName))
	} else {
		// Write back modified content
		newContent := strings.Join(newLines, "\n")
		// Clean up trailing/leading newlines that might have been left behind
		newContent = strings.TrimSpace(newContent) + "\n"
		// #nosec G306 - Git hooks need to be executable
		if err := os.WriteFile(hookPath, []byte(newContent), 0750); err != nil {
			return fmt.Errorf("failed to write %s hook: %w", hookName, err)
		}
		out.Info("Removed Stackit verification from existing %s hook.", strings.ToLower(displayName))
	}

	return nil
}
