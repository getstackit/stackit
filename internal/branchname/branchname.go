// Package branchname sanitizes, validates, and generates Git branch names.
package branchname

import (
	"regexp"
	"strings"
)

const (
	// MaxByteLength is the maximum length for a branch name.
	// Git refs have a max length of 256 bytes, minus 22 for "refs/stackit/metadata/"
	MaxByteLength = 234

	// errTrailingDotOrSlash is the error reason for branch names ending in . or /
	errTrailingDotOrSlash = "cannot end with a dot or slash"

	// lockSuffix is reserved by Git for its lock files: no slash-separated
	// component of a ref name may end with it.
	lockSuffix = ".lock"
)

var (
	// invalidCharsRegex matches characters that are not valid in branch names.
	// Valid characters: letters, numbers, -, _, /, .
	invalidCharsRegex = regexp.MustCompile(`[^-_/.a-zA-Z0-9]+`)

	// hyphenRunRegex, dotRunRegex, and slashRunRegex match runs of the same
	// separator for collapsing; Git rejects ".." and "//" in branch names.
	hyphenRunRegex = regexp.MustCompile(`-+`)
	dotRunRegex    = regexp.MustCompile(`\.{2,}`)
	slashRunRegex  = regexp.MustCompile(`/{2,}`)

	// conventionalCommitPrefixRegex matches conventional commit prefixes like "feat:", "fix(scope):",
	// and the breaking-change forms "feat!:" and "fix(scope)!:".
	conventionalCommitPrefixRegex = regexp.MustCompile(`^(feat|fix|chore|docs|style|refactor|perf|test|build|ci)(\([^)]+\))?!?:\s*`)
)

// Sanitize turns arbitrary text into a valid branch name by replacing invalid
// characters. A non-empty result always passes Validate.
func Sanitize(name string) string {
	// Replace invalid characters with hyphens
	name = invalidCharsRegex.ReplaceAllString(name, "-")

	// Collapse runs of separators. Hyphens go last because repairing path
	// components can introduce a new run ("x-.lock" becomes "x--lock").
	name = dotRunRegex.ReplaceAllString(name, ".")
	name = slashRunRegex.ReplaceAllString(name, "/")
	name = sanitizeComponents(name)
	name = hyphenRunRegex.ReplaceAllString(name, "-")

	// Limit length before trimming the ends, so a cut that lands on a
	// separator is cleaned up too
	if len(name) > MaxByteLength {
		name = name[:MaxByteLength]
	}

	// Trim the ends last: replacing a trailing invalid character or cutting
	// the name can expose a dot or slash that Git rejects there ("see foo.)"
	// must not become "see-foo."). A leading dot is trimmed too, since
	// trimming a hyphen can expose one ("-.foo" would otherwise start ".").
	name = strings.TrimLeft(name, "-/.")
	name = strings.TrimRight(name, "-/.")

	// The cut or the trim can also expose a ".lock" suffix ("Cargo.lock-").
	return replaceLockSuffix(name)
}

// sanitizeComponents applies Git's per-component rules: no slash-separated
// component may begin with a dot or end with ".lock". Components left empty
// are dropped so the result never contains "//".
func sanitizeComponents(name string) string {
	components := strings.Split(name, "/")
	kept := components[:0]
	for _, component := range components {
		component = replaceLockSuffix(strings.TrimLeft(component, "."))
		if component != "" {
			kept = append(kept, component)
		}
	}
	return strings.Join(kept, "/")
}

// replaceLockSuffix rewrites a trailing ".lock" as "-lock", keeping the word
// readable in the branch name ("update-Cargo.lock" becomes "update-Cargo-lock").
func replaceLockSuffix(name string) string {
	if base, ok := strings.CutSuffix(name, lockSuffix); ok {
		return base + "-lock"
	}
	return name
}

// Validate checks if a branch name is valid according to Git rules.
// Returns an error describing the issue if invalid, nil if valid.
func Validate(name string) error {
	if name == "" {
		return &InvalidError{Name: name, Reason: "branch name cannot be empty"}
	}

	// Check for invalid characters
	if invalidCharsRegex.MatchString(name) {
		return &InvalidError{Name: name, Reason: "contains invalid characters (only letters, numbers, -, _, /, . are allowed)"}
	}

	// Check for consecutive dots (Git disallows "..")
	if strings.Contains(name, "..") {
		return &InvalidError{Name: name, Reason: "cannot contain consecutive dots (..)"}
	}

	// Check for leading hyphen
	if strings.HasPrefix(name, "-") {
		return &InvalidError{Name: name, Reason: "cannot start with a hyphen"}
	}

	// Check for trailing dot or slash
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, "/") {
		return &InvalidError{Name: name, Reason: errTrailingDotOrSlash}
	}

	// Check for leading slash
	if strings.HasPrefix(name, "/") {
		return &InvalidError{Name: name, Reason: "cannot start with a slash"}
	}

	// Check for consecutive slashes
	if strings.Contains(name, "//") {
		return &InvalidError{Name: name, Reason: "cannot contain consecutive slashes"}
	}

	// Check per-component rules: Git rejects a component that starts with a
	// dot (".github", "docs/.env") or ends with ".lock" ("Cargo.lock").
	for component := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(component, ".") {
			return &InvalidError{Name: name, Reason: "path components cannot start with a dot"}
		}
		if strings.HasSuffix(component, lockSuffix) {
			return &InvalidError{Name: name, Reason: "path components cannot end with .lock"}
		}
	}

	// Check length
	if len(name) > MaxByteLength {
		return &InvalidError{Name: name, Reason: "exceeds maximum length of 234 characters"}
	}

	return nil
}

// InvalidError reports why a branch name is invalid.
type InvalidError struct {
	Name   string
	Reason string
}

func (e *InvalidError) Error() string {
	return "invalid branch name \"" + e.Name + "\": " + e.Reason
}

// FromMessage generates a branch name from a commit message subject.
func FromMessage(message string) string {
	if message == "" {
		return ""
	}

	// Take first line of message (subject line)
	firstLine, _, _ := strings.Cut(message, "\n")
	subject := strings.TrimSpace(firstLine)

	// Remove common prefixes like "feat:", "fix:", etc. if present (with optional scope)
	subject = conventionalCommitPrefixRegex.ReplaceAllString(subject, "")

	// Truncate to a reasonable length for branch names (before sanitization)
	// Aim for ~50 characters to leave room for username/date prefixes
	maxSubjectLength := 50
	if len(subject) > maxSubjectLength {
		// Try to truncate at word boundary
		truncated := subject[:maxSubjectLength]
		lastSpace := strings.LastIndex(truncated, " ")
		if lastSpace > maxSubjectLength/2 {
			// If we can find a space in the second half, truncate there
			subject = truncated[:lastSpace]
		} else {
			// Otherwise just truncate
			subject = truncated
		}
	}

	// Sanitize and return
	return Sanitize(subject)
}
