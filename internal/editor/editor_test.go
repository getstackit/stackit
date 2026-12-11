package editor

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/term"
)

// isolateEditorEnv clears every editor source git consults and points git at
// an empty config outside any repository, so each case sets only what it
// asserts on. Tests using it cannot run in parallel (t.Setenv/t.Chdir).
func isolateEditorEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_CEILING_DIRECTORIES", dir)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("TERM", "xterm")
	// git treats a set-but-empty GIT_EDITOR as an explicit (empty) editor,
	// so these must be unset, not blank. t.Setenv registers the restore.
	for _, key := range []string{"GIT_EDITOR", "VISUAL", "EDITOR"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

// setEnvIfNonEmpty sets key only when value is non-empty, leaving it unset
// otherwise (see isolateEditorEnv).
func setEnvIfNonEmpty(t *testing.T, key, value string) {
	t.Helper()
	if value != "" {
		t.Setenv(key, value)
	}
}

// setCoreEditor configures core.editor through git's environment-supplied
// config, which git var reads like any other config scope.
func setCoreEditor(t *testing.T, editor string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.editor")
	t.Setenv("GIT_CONFIG_VALUE_0", editor)
}

// TestResolve pins stackit's editor choice to git's own precedence:
// GIT_EDITOR > core.editor > VISUAL > EDITOR.
func TestResolve(t *testing.T) {
	tests := []struct {
		name       string
		gitEditor  string
		coreEditor string
		visual     string
		editor     string
		want       string
	}{
		{
			name:       "GIT_EDITOR wins over everything",
			gitEditor:  "git-ed",
			coreEditor: "core-ed",
			visual:     "visual-ed",
			editor:     "plain-ed",
			want:       "git-ed",
		},
		{
			name:       "core.editor wins over VISUAL and EDITOR",
			coreEditor: "core-ed",
			visual:     "visual-ed",
			editor:     "plain-ed",
			want:       "core-ed",
		},
		{
			name:   "VISUAL wins over EDITOR",
			visual: "visual-ed",
			editor: "plain-ed",
			want:   "visual-ed",
		},
		{
			name:   "falls back to EDITOR",
			editor: "plain-ed",
			want:   "plain-ed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEditorEnv(t)
			setEnvIfNonEmpty(t, "GIT_EDITOR", tt.gitEditor)
			setEnvIfNonEmpty(t, "VISUAL", tt.visual)
			setEnvIfNonEmpty(t, "EDITOR", tt.editor)
			if tt.coreEditor != "" {
				setCoreEditor(t, tt.coreEditor)
			}

			got, err := resolve(allowInteractive)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

// TestResolveGuardsNonEnvironmentEditor covers scripts that drive stackit with
// a non-interactive EDITOR while a global core.editor is set. git picks
// core.editor, which can hang without a TTY, so the interactive guard must
// apply even though EDITOR is set.
func TestResolveGuardsNonEnvironmentEditor(t *testing.T) {
	tests := []struct {
		name       string
		gitEditor  string
		coreEditor string
		editor     string
		wantErr    error
		want       string
	}{
		{
			name:       "core.editor outranking EDITOR is refused without a TTY",
			coreEditor: "core-ed",
			editor:     "script-ed",
			wantErr:    term.ErrInteractiveDisabled,
		},
		{
			name:    "vi fallback is refused without a TTY",
			wantErr: term.ErrInteractiveDisabled,
		},
		{
			name:   "EDITOR chosen by git is allowed without a TTY",
			editor: "script-ed",
			want:   "script-ed",
		},
		{
			name:       "GIT_EDITOR outranking core.editor is allowed without a TTY",
			gitEditor:  "script-ed",
			coreEditor: "core-ed",
			want:       "script-ed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEditorEnv(t)
			setEnvIfNonEmpty(t, "GIT_EDITOR", tt.gitEditor)
			setEnvIfNonEmpty(t, "EDITOR", tt.editor)
			if tt.coreEditor != "" {
				setCoreEditor(t, tt.coreEditor)
			}
			got, err := resolve(denyInteractive)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func allowInteractive() error { return nil }

func denyInteractive() error { return term.ErrInteractiveDisabled }
