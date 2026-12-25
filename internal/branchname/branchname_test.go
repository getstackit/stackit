package branchname

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSanitize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "simple name passes through",
			input:    "feature",
			expected: "feature",
		},
		{
			name:     "spaces replaced with hyphens",
			input:    "my feature branch",
			expected: "my-feature-branch",
		},
		{
			name:     "special characters replaced",
			input:    "feature!@#$%^&*()",
			expected: "feature",
		},
		{
			name:     "underscores preserved",
			input:    "my_feature_branch",
			expected: "my_feature_branch",
		},
		{
			name:     "slashes preserved",
			input:    "feature/my-branch",
			expected: "feature/my-branch",
		},
		{
			name:     "dots preserved",
			input:    "feature.v1.0",
			expected: "feature.v1.0",
		},
		{
			name:     "trailing dots removed",
			input:    "feature...",
			expected: "feature",
		},
		{
			name:     "trailing slashes removed",
			input:    "feature///",
			expected: "feature",
		},
		{
			name:     "multiple consecutive hyphens collapsed",
			input:    "my---feature---branch",
			expected: "my-feature-branch",
		},
		{
			name:     "leading hyphens trimmed",
			input:    "---feature",
			expected: "feature",
		},
		{
			name:     "trailing hyphens trimmed",
			input:    "feature---",
			expected: "feature",
		},
		{
			name:     "mixed invalid characters",
			input:    "feat: add new feature!",
			expected: "feat-add-new-feature",
		},
		{
			name:     "numbers preserved",
			input:    "feature123",
			expected: "feature123",
		},
		{
			name:     "mixed case preserved",
			input:    "MyFeatureBranch",
			expected: "MyFeatureBranch",
		},
		{
			name:     "empty string returns empty",
			input:    "",
			expected: "",
		},
		{
			name:     "only special chars returns empty",
			input:    "!@#$%",
			expected: "",
		},
		{
			name:     "trailing dot exposed by replaced character removed",
			input:    "fix bug (see foo.)",
			expected: "fix-bug-see-foo",
		},
		{
			name:     "trailing slash exposed by replaced character removed",
			input:    "update docs/!",
			expected: "update-docs",
		},
		{
			name:     "leading slashes trimmed",
			input:    "/feature",
			expected: "feature",
		},
		{
			name:     "consecutive dots collapsed",
			input:    "v1..2",
			expected: "v1.2",
		},
		{
			name:     "consecutive slashes collapsed",
			input:    "feature//my-branch",
			expected: "feature/my-branch",
		},
		{
			name:     "lock suffix rewritten",
			input:    "update Cargo.lock",
			expected: "update-Cargo-lock",
		},
		{
			name:     "lock suffix rewritten in inner component",
			input:    "deps.lock/bump",
			expected: "deps-lock/bump",
		},
		{
			name:     "lock suffix after hyphen does not leave a hyphen run",
			input:    "update -.lock",
			expected: "update-lock",
		},
		{
			name:     "leading dot stripped from component",
			input:    "update docs/.env",
			expected: "update-docs/env",
		},
		{
			name:     "leading dot stripped from first component",
			input:    ".github workflows",
			expected: "github-workflows",
		},
		{
			name:     "component of only dots dropped",
			input:    "a/./b",
			expected: "a/b",
		},
		{
			name:     "leading dot exposed by trimmed hyphen removed",
			input:    "-.foo",
			expected: "foo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := Sanitize(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestSanitize_MaxLength(t *testing.T) {
	t.Parallel()

	// Create a string longer than MaxByteLength
	longName := strings.Repeat("a", MaxByteLength+50)

	result := Sanitize(longName)

	require.LessOrEqual(t, len(result), MaxByteLength)
	require.Len(t, result, MaxByteLength)
}

func TestSanitize_MaxLengthTrimsTrailingHyphen(t *testing.T) {
	t.Parallel()

	// Create a string that when truncated would end with a hyphen
	// MaxByteLength is 234, so we create a string where position 234 is a hyphen
	longName := strings.Repeat("a", MaxByteLength-1) + "-" + strings.Repeat("b", 50)

	result := Sanitize(longName)

	require.LessOrEqual(t, len(result), MaxByteLength)
	require.False(t, strings.HasSuffix(result, "-"), "result should not end with hyphen")
}

func TestSanitize_MaxLengthTrimsTrailingDot(t *testing.T) {
	t.Parallel()

	longName := strings.Repeat("a", MaxByteLength-1) + "." + strings.Repeat("b", 50)

	result := Sanitize(longName)

	require.Equal(t, strings.Repeat("a", MaxByteLength-1), result)
}

func TestSanitize_ResultPassesValidate(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"fix bug (see foo.)",
		"update docs/!",
		"/-/feature",
		"a..b//c",
		"-./feature/.-",
		"release v2.0.!",
		strings.Repeat("a", MaxByteLength-1) + "/" + strings.Repeat("b", 50),
		"update Cargo.lock",
		"Cargo.lock!",
		"x.lock.lock",
		".github/.workflows/.lock",
		strings.Repeat("a", MaxByteLength-5) + ".lock" + strings.Repeat("b", 50),
	}

	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			result := Sanitize(input)
			require.NotEmpty(t, result)
			require.NoError(t, Validate(result))
		})
	}
}

func TestFromMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		message  string
		expected string
	}{
		{
			name:     "simple message",
			message:  "Add new feature",
			expected: "Add-new-feature",
		},
		{
			name:     "message with conventional commit prefix feat",
			message:  "feat: add new feature",
			expected: "add-new-feature",
		},
		{
			name:     "message with conventional commit prefix fix",
			message:  "fix: resolve bug",
			expected: "resolve-bug",
		},
		{
			name:     "message with conventional commit prefix chore",
			message:  "chore: update dependencies",
			expected: "update-dependencies",
		},
		{
			name:     "message with conventional commit prefix docs",
			message:  "docs: update readme",
			expected: "update-readme",
		},
		{
			name:     "message with conventional commit prefix style",
			message:  "style: format code",
			expected: "format-code",
		},
		{
			name:     "message with conventional commit prefix refactor",
			message:  "refactor: improve structure",
			expected: "improve-structure",
		},
		{
			name:     "message with conventional commit prefix perf",
			message:  "perf: optimize query",
			expected: "optimize-query",
		},
		{
			name:     "message with conventional commit prefix test",
			message:  "test: add unit tests",
			expected: "add-unit-tests",
		},
		{
			name:     "message with conventional commit prefix build",
			message:  "build: update config",
			expected: "update-config",
		},
		{
			name:     "breaking change marker",
			message:  "feat!: drop legacy config",
			expected: "drop-legacy-config",
		},
		{
			name:     "breaking change marker after scope",
			message:  "fix(api)!: rename status field",
			expected: "rename-status-field",
		},
		{
			name:     "message with conventional commit prefix ci",
			message:  "ci: update pipeline",
			expected: "update-pipeline",
		},
		{
			name:     "multiline message uses first line only",
			message:  "First line\nSecond line\nThird line",
			expected: "First-line",
		},
		{
			name:     "message with special characters",
			message:  "Add feature! (for users)",
			expected: "Add-feature-for-users",
		},
		{
			name:     "empty message returns empty",
			message:  "",
			expected: "",
		},
		{
			name:     "whitespace only message",
			message:  "   ",
			expected: "",
		},
		{
			name:     "message with leading/trailing whitespace",
			message:  "  Add feature  ",
			expected: "Add-feature",
		},
		{
			name:     "prefix without space after colon",
			message:  "feat:add feature",
			expected: "add-feature",
		},
		{
			name:     "long message gets truncated",
			message:  "feat: add a very long feature description that should be truncated to fit in branch names",
			expected: "add-a-very-long-feature-description-that-should",
		},
		{
			name:     "message with scope prefix",
			message:  "fix(ai): enhance error reporting",
			expected: "enhance-error-reporting",
		},
		{
			name:     "message ending in a lock file",
			message:  "chore: update Cargo.lock",
			expected: "update-Cargo-lock",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := FromMessage(tt.message)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		branchName  string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "valid simple name",
			branchName:  "feature",
			expectError: false,
		},
		{
			name:        "valid with slashes",
			branchName:  "feature/my-branch",
			expectError: false,
		},
		{
			name:        "valid with dots",
			branchName:  "feature.v1.0",
			expectError: false,
		},
		{
			name:        "valid with underscores",
			branchName:  "my_feature_branch",
			expectError: false,
		},
		{
			name:        "valid with hyphens",
			branchName:  "my-feature-branch",
			expectError: false,
		},
		{
			name:        "empty name",
			branchName:  "",
			expectError: true,
			errorMsg:    "cannot be empty",
		},
		{
			name:        "contains space",
			branchName:  "my feature",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "contains colon",
			branchName:  "feat:branch",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "contains tilde",
			branchName:  "branch~1",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "contains caret",
			branchName:  "branch^2",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "contains asterisk",
			branchName:  "branch*",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "contains question mark",
			branchName:  "branch?",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "contains brackets",
			branchName:  "branch[0]",
			expectError: true,
			errorMsg:    "invalid characters",
		},
		{
			name:        "consecutive dots",
			branchName:  "branch..name",
			expectError: true,
			errorMsg:    "consecutive dots",
		},
		{
			name:        "leading hyphen",
			branchName:  "-branch",
			expectError: true,
			errorMsg:    "cannot start with a hyphen",
		},
		{
			name:        "trailing dot",
			branchName:  "branch.",
			expectError: true,
			errorMsg:    "cannot end with a dot or slash",
		},
		{
			name:        "trailing slash",
			branchName:  "branch/",
			expectError: true,
			errorMsg:    "cannot end with a dot or slash",
		},
		{
			name:        "leading slash",
			branchName:  "/branch",
			expectError: true,
			errorMsg:    "cannot start with a slash",
		},
		{
			name:        "consecutive slashes",
			branchName:  "branch//name",
			expectError: true,
			errorMsg:    "consecutive slashes",
		},
		{
			name:        "leading dot",
			branchName:  ".branch",
			expectError: true,
			errorMsg:    "cannot start with a dot",
		},
		{
			name:        "component with leading dot",
			branchName:  "feature/.env",
			expectError: true,
			errorMsg:    "cannot start with a dot",
		},
		{
			name:        "lock suffix",
			branchName:  "Cargo.lock",
			expectError: true,
			errorMsg:    "cannot end with .lock",
		},
		{
			name:        "component with lock suffix",
			branchName:  "deps.lock/bump",
			expectError: true,
			errorMsg:    "cannot end with .lock",
		},
		{
			name:        "lock without dot is valid",
			branchName:  "update-Cargo-lock",
			expectError: false,
		},
		{
			name:        "too long",
			branchName:  strings.Repeat("a", MaxByteLength+1),
			expectError: true,
			errorMsg:    "exceeds maximum length",
		},
		{
			name:        "max length is valid",
			branchName:  strings.Repeat("a", MaxByteLength),
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := Validate(tt.branchName)
			if tt.expectError {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.errorMsg)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
