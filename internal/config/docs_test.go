package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGenerateConfigDocs(t *testing.T) {
	t.Parallel()

	docs := GenerateConfigDocs()

	// Should have markdown headers
	require.Contains(t, docs, "## Branch naming")
	require.Contains(t, docs, "## Stack topology")
	require.Contains(t, docs, "## PR submission")
	require.Contains(t, docs, "## GitHub integration")
	require.Contains(t, docs, "## PR navigation")

	// Should have option documentation
	require.Contains(t, docs, "### branch.pattern")
	require.Contains(t, docs, "### stack.shape")
	require.Contains(t, docs, "### submit.footer")
	require.Contains(t, docs, "### github.stack")
	require.Contains(t, docs, "### navigation.when")

	// Should have examples
	require.Contains(t, docs, "```bash")
	require.Contains(t, docs, "stackit config set")
}

func TestGenerateConfigDocs_AllOptionsIncluded(t *testing.T) {
	t.Parallel()

	docs := GenerateConfigDocs()

	// All options should be documented
	for _, opt := range Options {
		// Skip hooks since they're documented separately in the manual section
		if opt.Section == SectionHooks {
			continue
		}

		title := opt.YAMLPath
		if title == "" {
			title = opt.CLIKey()
		}
		_, section, ok := strings.Cut(docs, "### "+title+"\n")
		require.True(t, ok, opt.YAMLPath)
		section, _, _ = strings.Cut(section, "\n##")
		require.Contains(t, section, "`"+string(opt.Type)+"`")
		if opt.GitKey == "" {
			require.NotContains(t, section, "stackit config set")
			continue
		}
		require.Contains(t, section, "`"+opt.GitKey+"`")
		key := opt.CLIKey()
		if opt.Type == StringList {
			key += ".add"
		}
		require.Contains(t, section, "stackit config set "+key+" ")
	}
}

func TestGenerateConfigDocs_ContainsDefaults(t *testing.T) {
	t.Parallel()

	docs := GenerateConfigDocs()

	// Check some key defaults are documented
	require.Contains(t, docs, "**Default** `true`", "Should document boolean default")
	require.Contains(t, docs, "**Default** `10`", "Should document integer default")
}

func TestGenerateConfigDocs_ContainsValidValues(t *testing.T) {
	t.Parallel()

	docs := GenerateConfigDocs()

	// Check that enum options have their valid values listed
	require.Contains(t, docs, "`squash`", "Should list merge method options")
	require.Contains(t, docs, "`always`", "Should list navigation.when options")
	require.Contains(t, docs, "`body`", "Should list navigation.location options")
}

func TestGenerateConfigDocs_Deterministic(t *testing.T) {
	t.Parallel()

	docs1 := GenerateConfigDocs()
	docs2 := GenerateConfigDocs()

	require.Equal(t, docs1, docs2, "Docs generation should be deterministic")
}

func TestGenerateConfigDocs_ValidMarkdown(t *testing.T) {
	t.Parallel()

	docs := GenerateConfigDocs()

	// Check markdown structure is valid
	lines := strings.Split(docs, "\n")
	inCodeBlock := false

	for i, line := range lines {
		if strings.HasPrefix(line, "```") {
			inCodeBlock = !inCodeBlock
		}

		// Headers outside code blocks should be properly formatted
		if !inCodeBlock && strings.HasPrefix(line, "#") {
			// Should have space after #
			if len(line) > 1 && line[1] != '#' && line[1] != ' ' {
				t.Errorf("Line %d has invalid header format: %q", i+1, line)
			}
		}
	}

	// Code blocks should be balanced
	require.False(t, inCodeBlock, "Unbalanced code blocks in generated docs")
}
