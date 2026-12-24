package output

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetLogLevel(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		expected slog.Level
	}{
		{
			name:     "empty defaults to info",
			envValue: "",
			expected: slog.LevelInfo,
		},
		{
			name:     "debug level",
			envValue: "debug",
			expected: slog.LevelDebug,
		},
		{
			name:     "DEBUG uppercase",
			envValue: "DEBUG",
			expected: slog.LevelDebug,
		},
		{
			name:     "info level",
			envValue: "info",
			expected: slog.LevelInfo,
		},
		{
			name:     "INFO uppercase",
			envValue: "INFO",
			expected: slog.LevelInfo,
		},
		{
			name:     "warn level",
			envValue: "warn",
			expected: slog.LevelWarn,
		},
		{
			name:     "warning level",
			envValue: "warning",
			expected: slog.LevelWarn,
		},
		{
			name:     "error level",
			envValue: "error",
			expected: slog.LevelError,
		},
		{
			name:     "ERROR uppercase",
			envValue: "ERROR",
			expected: slog.LevelError,
		},
		{
			name:     "invalid value defaults to info",
			envValue: "invalid",
			expected: slog.LevelInfo,
		},
		{
			name:     "mixed case Debug",
			envValue: "Debug",
			expected: slog.LevelDebug,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("STACKIT_LOG_LEVEL", tt.envValue)

			got := getLogLevel()
			if got != tt.expected {
				t.Errorf("getLogLevel() = %v, want %v", got, tt.expected)
			}
		})
	}
}

// formatCounter counts how often fmt formats it, to prove a dropped log line
// never pays for its message.
type formatCounter struct{ calls int }

func (f *formatCounter) String() string {
	f.calls++
	return "formatted"
}

func newBufferLogger(level slog.Level) (*FileLogger, *bytes.Buffer) {
	var buf bytes.Buffer
	handler := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: level})
	return &FileLogger{logger: slog.New(handler)}, &buf
}

func TestFileLoggerSkipsDisabledLevels(t *testing.T) {
	t.Parallel()

	logger, buf := newBufferLogger(slog.LevelInfo)
	counter := &formatCounter{}

	logger.Debug("git %s", counter)
	logger.Trace("git status", 10, false, errors.New("boom"), slog.String("cmd", "git status"))

	require.Zero(t, counter.calls, "a dropped Debug line must not format its arguments")
	require.Empty(t, buf.String())

	logger.Info("git %s", counter)

	require.Equal(t, 1, counter.calls)
	require.Contains(t, buf.String(), "msg=\"git formatted\"")
}

func TestFileLoggerWritesEnabledDebugAndTrace(t *testing.T) {
	t.Parallel()

	logger, buf := newBufferLogger(slog.LevelDebug)

	logger.Debug("git %s", "status")
	logger.Trace("git status", 10, false, errors.New("boom"), slog.String("cmd", "git status"))

	out := buf.String()
	require.Contains(t, out, "msg=\"git status\"")
	require.Contains(t, out, "msg=[st-trace]")
	require.Contains(t, out, "op=\"git status\"")
	require.Contains(t, out, "ok=false")
	require.Contains(t, out, "err=boom")
}
