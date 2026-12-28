package git

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Hunk represents a single hunk of changes in a diff
type Hunk struct {
	File          string // File path
	OldStart      int    // Line number in old file (1-indexed)
	OldCount      int    // Number of lines in old file
	NewStart      int    // Line number in new file (1-indexed)
	NewCount      int    // Number of lines in new file
	Content       string // The actual diff content (including header)
	IndexLine     string // The index line from the diff (e.g., "index abc123..def456 100644") for --3way merging
	Binary        bool   // True if this represents a binary file change
	IsNewFile     bool   // True if this hunk is for a newly created file
	IsDeletedFile bool   // True if this hunk is for a deleted file
	FileMode      string // File mode (e.g., "100644", "100755") for new/deleted files
}

// Hunks is an ordered collection of diff hunks.
type Hunks []Hunk

// hunkHeaderRegex matches hunk headers and captures any trailing section-heading
// text after the closing "@@":
// @@ -old_start,old_count +new_start,new_count @@ suffix
// Example: @@ -10,5 +10,6 @@ func Foo()
var hunkHeaderRegex = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)`)

// hunkHeader is the parsed form of a unified diff "@@" hunk header line.
type hunkHeader struct {
	OldStart, OldCount int
	NewStart, NewCount int
	Suffix             string // section-heading text after the closing "@@", including its leading space
}

// parseHunkHeader parses a unified diff hunk header line. ok is false when the
// line is not a hunk header.
func parseHunkHeader(line string) (header hunkHeader, ok bool) {
	match := hunkHeaderRegex.FindStringSubmatch(line)
	if match == nil {
		return hunkHeader{}, false
	}
	return hunkHeader{
		OldStart: parseInt(match[1]),
		OldCount: parseHunkCount(match[2]),
		NewStart: parseInt(match[3]),
		NewCount: parseHunkCount(match[4]),
		Suffix:   match[5],
	}, true
}

// diffGitHeaderPath extracts the post-image path from a
// "diff --git a/<old> b/<new>" header line.
//
// Git does not quote paths that contain spaces, so splitting the header on
// spaces misreads them ("a/my file.go b/my file.go" would yield "file.go").
// When the old and new paths match (everything but renames and copies), the
// header is two equal halves around " b/", which also handles paths that
// themselves contain " b/". Otherwise the last " b/" starts the new path.
//
// Paths with quotes, backslashes, or control characters are quoted, as are
// non-ASCII ones in a patch file made with Git's default core.quotePath. Either
// side of a rename can be quoted on its own.
func diffGitHeaderPath(line string) (string, bool) {
	header, ok := strings.CutPrefix(line, "diff --git ")
	if !ok {
		return "", false
	}
	// An unquoted path never contains a quote, and a quote inside a quoted one is
	// escaped, so ` "b/` can only be the start of a quoted new path.
	if i := strings.LastIndex(header, ` "b/`); i >= 0 {
		// Git's C-style escapes are a subset of Go's.
		path, err := strconv.Unquote(header[i+1:])
		if err != nil {
			return "", false
		}
		return strings.TrimPrefix(path, "b/"), true
	}
	if quoted, err := strconv.QuotedPrefix(header); err == nil {
		return strings.CutPrefix(header[len(quoted):], " b/")
	}
	rest, ok := strings.CutPrefix(header, "a/")
	if !ok {
		return "", false
	}
	if half := len(rest) - len(" b/"); half > 0 && half%2 == 0 {
		n := half / 2
		if rest[n:n+3] == " b/" && rest[:n] == rest[n+3:] {
			return rest[:n], true
		}
	}
	i := strings.LastIndex(rest, " b/")
	if i < 0 {
		return "", false
	}
	return rest[i+len(" b/"):], true
}

// ParseDiffOutput parses a diff output into structured hunks
func ParseDiffOutput(diffOutput string) (Hunks, error) {
	if diffOutput == "" {
		return Hunks{}, nil
	}

	var hunks Hunks

	var currentHunk *Hunk
	var currentFile string
	var currentIndexLine string
	var currentIsNewFile bool
	var currentIsDeletedFile bool
	var currentFileMode string
	var hunkLines []string
	var crlfPatch bool

	for rawLine := range strings.SplitSeq(diffOutput, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		// Check for file header (starts with "diff --git" or "--- a/" or "+++ b/")
		if strings.HasPrefix(line, "diff --git") {
			// Git ends its own header lines with a bare LF, so a CR here means
			// the patch file itself was saved with CRLF line endings.
			crlfPatch = strings.HasSuffix(rawLine, "\r")
			// Save previous hunk if exists
			if currentHunk != nil {
				currentHunk.Content = strings.Join(hunkLines, "\n")
				hunks = append(hunks, *currentHunk)
				currentHunk = nil
				hunkLines = nil
			}
			path, ok := diffGitHeaderPath(line)
			if !ok {
				// Keeping the previous path would apply these hunks to that file.
				return nil, fmt.Errorf("cannot read the file path in diff header %q", line)
			}
			currentFile = path
			// Reset state for new file diff
			currentIndexLine = ""
			currentIsNewFile = false
			currentIsDeletedFile = false
			currentFileMode = ""
			continue
		}

		// Detect new file mode (e.g., "new file mode 100644")
		// This line appears between "diff --git" and "index" for new files
		if after, ok := strings.CutPrefix(line, "new file mode "); ok {
			currentFileMode = after
			currentIsNewFile = true
			continue
		}

		// Detect deleted file mode (e.g., "deleted file mode 100644")
		// This line appears between "diff --git" and "index" for deleted files
		if after, ok := strings.CutPrefix(line, "deleted file mode "); ok {
			currentFileMode = after
			currentIsDeletedFile = true
			continue
		}

		// Capture the index line (e.g., "index abc123..def456 100644")
		// This is needed for --3way merge to work
		if strings.HasPrefix(line, "index ") {
			currentIndexLine = line
			continue
		}

		// Detect new file via "--- /dev/null" as fallback when "new file mode" is missing.
		// This can happen with certain git diff formats (e.g., git diff main..HEAD).
		// Inside a hunk the same text is a removed "-- /dev/null" line, not a header.
		if currentHunk == nil && line == "--- /dev/null" {
			currentIsNewFile = true
			continue
		}

		// Detect deleted file via "+++ /dev/null" as fallback when "deleted file mode" is missing.
		if currentHunk == nil && line == "+++ /dev/null" {
			currentIsDeletedFile = true
			continue
		}

		// Check for binary file marker
		// Format: "Binary files a/path and b/path differ"
		if strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ") {
			// Save previous hunk if exists
			if currentHunk != nil {
				currentHunk.Content = strings.Join(hunkLines, "\n")
				hunks = append(hunks, *currentHunk)
				currentHunk = nil
				hunkLines = nil
			}
			// Create a binary file hunk
			hunks = append(hunks, Hunk{
				File:      currentFile,
				Content:   line,
				IndexLine: currentIndexLine,
				Binary:    true,
			})
			continue
		}

		// Check for hunk header
		if header, ok := parseHunkHeader(line); ok {
			// Save previous hunk if exists
			if currentHunk != nil {
				currentHunk.Content = strings.Join(hunkLines, "\n")
				hunks = append(hunks, *currentHunk)
			}

			currentHunk = &Hunk{
				File:          currentFile,
				OldStart:      header.OldStart,
				OldCount:      header.OldCount,
				NewStart:      header.NewStart,
				NewCount:      header.NewCount,
				IndexLine:     currentIndexLine,
				IsNewFile:     currentIsNewFile,
				IsDeletedFile: currentIsDeletedFile,
				FileMode:      currentFileMode,
			}
			hunkLines = []string{line}
			continue
		}

		// Accumulate hunk content. A CR is part of the file's own line ending, so
		// keep it: a patch without it does not apply to a CRLF file. Only the CR
		// added by a CRLF patch file is dropped.
		if currentHunk != nil {
			if crlfPatch {
				rawLine = strings.TrimSuffix(rawLine, "\r")
			}
			hunkLines = append(hunkLines, rawLine)
		}
	}

	// Save last hunk
	if currentHunk != nil {
		currentHunk.Content = strings.Join(hunkLines, "\n")
		hunks = append(hunks, *currentHunk)
	}

	return hunks, nil
}

// parseInt parses a string to int, returns 0 if empty or invalid
func parseInt(s string) int {
	result, _ := strconv.Atoi(s)
	return result
}

// parseHunkCount parses the optional count capture group from a hunk header
// (e.g. the "3" in "@@ -1,3 +1,3 @@"). Unified diff omits the count only when
// it is 1, so an empty capture means "1", not "0" - unlike an explicit "0"
// (e.g. "@@ -0,0 +1,3 @@" for a new file), which must stay 0.
func parseHunkCount(raw string) int {
	if raw == "" {
		return 1
	}
	return parseInt(raw)
}

// Patch constructs a unified diff patch from the selected hunks.
// The patch can be applied using git apply --cached to stage specific hunks.
// Binary files are handled separately as they have a different diff format.
func (hunks Hunks) Patch() string {
	if len(hunks) == 0 {
		return ""
	}

	// Separate binary and text hunks, group by file
	fileHunks := make(map[string][]Hunk)
	fileBinary := make(map[string]bool)
	fileNewFile := make(map[string]bool)
	fileDeletedFile := make(map[string]bool)
	fileMode := make(map[string]string)
	fileOrder := make([]string, 0)
	for _, h := range hunks {
		if _, exists := fileHunks[h.File]; !exists {
			fileOrder = append(fileOrder, h.File)
		}
		fileHunks[h.File] = append(fileHunks[h.File], h)
		if h.Binary {
			fileBinary[h.File] = true
		}
		if h.IsNewFile {
			fileNewFile[h.File] = true
			fileMode[h.File] = h.FileMode
		}
		if h.IsDeletedFile {
			fileDeletedFile[h.File] = true
			fileMode[h.File] = h.FileMode
		}
	}

	var sb strings.Builder

	// Build patch for each file
	for _, file := range fileOrder {
		hunksForFile := fileHunks[file]
		isNewFile := fileNewFile[file]
		isDeletedFile := fileDeletedFile[file]

		// Write diff header
		fmt.Fprintf(&sb, "diff --git a/%s b/%s\n", file, file)

		// Add new file mode line if this is a new file
		if isNewFile {
			mode := fileMode[file]
			if mode == "" {
				mode = "100644" // default mode for regular files
			}
			fmt.Fprintf(&sb, "new file mode %s\n", mode)
		}

		// Add deleted file mode line if this is a deleted file
		if isDeletedFile {
			mode := fileMode[file]
			if mode == "" {
				mode = "100644" // default mode for regular files
			}
			fmt.Fprintf(&sb, "deleted file mode %s\n", mode)
		}

		// Add index line if available (needed for --3way)
		if hunksForFile[0].IndexLine != "" {
			sb.WriteString(hunksForFile[0].IndexLine + "\n")
		}

		// Binary files have a different format - no ---/+++ lines
		if fileBinary[file] {
			// Binary files just have the "Binary files ... differ" line
			for _, h := range hunksForFile {
				sb.WriteString(h.Content)
				if !strings.HasSuffix(h.Content, "\n") {
					sb.WriteString("\n")
				}
			}
			continue
		}

		// Handle ---/+++ lines based on file type
		switch {
		case isNewFile:
			// New files use /dev/null as the old file path
			sb.WriteString("--- /dev/null\n")
			fmt.Fprintf(&sb, "+++ b/%s\n", file)
		case isDeletedFile:
			// Deleted files use /dev/null as the new file path
			fmt.Fprintf(&sb, "--- a/%s\n", file)
			sb.WriteString("+++ /dev/null\n")
		default:
			// Modified files use normal paths
			fmt.Fprintf(&sb, "--- a/%s\n", file)
			fmt.Fprintf(&sb, "+++ b/%s\n", file)
		}

		// Write each hunk
		for _, h := range hunksForFile {
			sb.WriteString(h.Content)
			// Ensure content ends with newline
			if !strings.HasSuffix(h.Content, "\n") {
				sb.WriteString("\n")
			}
		}
	}

	return sb.String()
}

// GenerateNewFileHunk creates a synthetic hunk for an untracked file.
// This allows new files to be included in hunk-based splitting.
func GenerateNewFileHunk(filePath string, content []byte) Hunk {
	lines := strings.Split(string(content), "\n")
	// Remove trailing empty line if present (file ends with newline)
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		sb.WriteString("+" + line + "\n")
	}

	return Hunk{
		File:      filePath,
		OldStart:  0,
		OldCount:  0,
		NewStart:  1,
		NewCount:  len(lines),
		Content:   sb.String(),
		IsNewFile: true,
		FileMode:  "100644",
	}
}

// LineCounts returns the number of added and removed lines in a hunk. Content
// starts at the @@ header, so a "+++" or "---" line is a change whose own text
// starts with "++" or "--", never a file header.
func (h Hunk) LineCounts() (added, removed int) {
	lines := strings.SplitSeq(h.Content, "\n")
	for line := range lines {
		if strings.HasPrefix(line, "+") {
			added++
		} else if strings.HasPrefix(line, "-") {
			removed++
		}
	}
	return added, removed
}
