package git

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDiffGitHeaderPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		line   string
		want   string
		wantOK bool
	}{
		{name: "simple path", line: "diff --git a/file.go b/file.go", want: "file.go", wantOK: true},
		{name: "nested path", line: "diff --git a/dir/sub/file.go b/dir/sub/file.go", want: "dir/sub/file.go", wantOK: true},
		{name: "path with spaces", line: "diff --git a/my dir/my file.go b/my dir/my file.go", want: "my dir/my file.go", wantOK: true},
		{name: "path containing b/ segment", line: "diff --git a/x b/y.go b/x b/y.go", want: "x b/y.go", wantOK: true},
		{name: "rename takes new path", line: "diff --git a/old.go b/new.go", want: "new.go", wantOK: true},
		{name: "rename with spaces", line: "diff --git a/old name.go b/new name.go", want: "new name.go", wantOK: true},
		{name: "quoted non-ASCII path", line: `diff --git "a/caf\303\251" "b/caf\303\251"`, want: "café", wantOK: true},
		{name: "quoted path with escapes", line: `diff --git "a/say \"hi\"\t\\.go" "b/say \"hi\"\t\\.go"`, want: "say \"hi\"\t\\.go", wantOK: true},
		{name: "rename to quoted path", line: `diff --git a/cafe "b/caf\303\251"`, want: "café", wantOK: true},
		{name: "rename from quoted path", line: `diff --git "a/caf\303\251" b/x b/cafe`, want: "x b/cafe", wantOK: true},
		{name: "unterminated quote", line: `diff --git "a/x" "b/x`, wantOK: false},
		{name: "header without prefixes", line: "diff --git file.go file.go", wantOK: false},
		{name: "not a diff header", line: "--- a/file.go", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := diffGitHeaderPath(tt.line)
			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestParseDiffOutput_PathWithSpaces(t *testing.T) {
	t.Parallel()

	diff := `diff --git a/first.go b/first.go
index 1111111..2222222 100644
--- a/first.go
+++ b/first.go
@@ -1 +1 @@
-a
+b
diff --git a/my dir/second file.go b/my dir/second file.go
index 3333333..4444444 100644
--- a/my dir/second file.go
+++ b/my dir/second file.go
@@ -1 +1 @@
-c
+d`

	hunks, err := ParseDiffOutput(diff)
	require.NoError(t, err)
	require.Len(t, hunks, 2)
	require.Equal(t, "first.go", hunks[0].File)
	require.Equal(t, "my dir/second file.go", hunks[1].File)
}

func TestParseDiffOutput_RejectsUnreadableHeader(t *testing.T) {
	t.Parallel()

	_, err := ParseDiffOutput("diff --git a/first.go b/first.go\n@@ -1 +1 @@\n-a\n+b\ndiff --git second.go second.go\n@@ -1 +1 @@\n-c\n+d")
	require.ErrorContains(t, err, "second.go")
}

func TestParseDiffOutput_HeaderLookalikesInsideHunk(t *testing.T) {
	t.Parallel()

	content := "@@ -1,2 +1,2 @@\n--- /dev/null\n-old\n+++ /dev/null\n+new"
	diff := "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n--- a/notes.txt\n+++ b/notes.txt\n" +
		content + "\n@@ -10 +10 @@\n-c\n+d"

	hunks, err := ParseDiffOutput(diff)
	require.NoError(t, err)
	require.Len(t, hunks, 2)
	require.Equal(t, content, hunks[0].Content)
	require.False(t, hunks[1].IsNewFile)
	require.False(t, hunks[1].IsDeletedFile)
}

func TestParseHunkHeader(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		line   string
		want   hunkHeader
		wantOK bool
	}{
		{
			name:   "explicit counts",
			line:   "@@ -10,5 +12,6 @@",
			want:   hunkHeader{OldStart: 10, OldCount: 5, NewStart: 12, NewCount: 6},
			wantOK: true,
		},
		{
			name:   "omitted counts default to one",
			line:   "@@ -3 +4 @@",
			want:   hunkHeader{OldStart: 3, OldCount: 1, NewStart: 4, NewCount: 1},
			wantOK: true,
		},
		{
			name:   "explicit zero count stays zero",
			line:   "@@ -0,0 +1,3 @@",
			want:   hunkHeader{OldStart: 0, OldCount: 0, NewStart: 1, NewCount: 3},
			wantOK: true,
		},
		{
			name:   "section heading suffix is captured",
			line:   "@@ -1,2 +1,3 @@ func Foo()",
			want:   hunkHeader{OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 3, Suffix: " func Foo()"},
			wantOK: true,
		},
		{
			name: "not a hunk header",
			line: "+@@ -1,2 +1,3 @@",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseHunkHeader(tt.line)
			require.Equal(t, tt.wantOK, ok)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestParseDiffOutput_CarriageReturns(t *testing.T) {
	t.Parallel()

	const (
		header = "diff --git a/f.txt b/f.txt\nindex 1111111..2222222 100644\n--- a/f.txt\n+++ b/f.txt\n"
		lfBody = "@@ -1,2 +1,2 @@\n one\n-two\n+TWO\n"
	)
	crlfBody := "@@ -1,2 +1,2 @@\n one\r\n-two\r\n+TWO\r\n"

	tests := []struct {
		name string
		diff string
		want string
	}{
		{name: "CRLF file keeps its line endings", diff: header + crlfBody, want: crlfBody},
		{name: "line ending change stays visible", diff: header + "@@ -1 +1 @@\n-one\r\n+one\n", want: "@@ -1 +1 @@\n-one\r\n+one\n"},
		{name: "patch file saved with CRLF is normalized", diff: strings.ReplaceAll(header+lfBody, "\n", "\r\n"), want: lfBody},
		{name: "CRLF file in a patch file saved with CRLF", diff: strings.ReplaceAll(header+crlfBody, "\n", "\r\n"), want: crlfBody},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			hunks, err := ParseDiffOutput(tt.diff)
			require.NoError(t, err)
			require.Len(t, hunks, 1)
			require.Equal(t, "f.txt", hunks[0].File)
			require.Equal(t, tt.want, hunks[0].Content)

			preview, _, _ := hunks[0].Preview(10)
			require.NotContains(t, preview, "\r")
		})
	}
}
