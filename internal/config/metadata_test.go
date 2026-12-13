package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Check declarations independently of Options so a missing entry cannot
// silently disappear from reset, the CLI and the generated reference.
func TestOptionsCoversAllKeys(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "keys.go", nil, 0)
	require.NoError(t, err)
	var declared, registered []string
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			// Approvals are local state, independent of project hook commands.
			if !strings.HasPrefix(name.Name, "Key") || name.Name == "KeyApprovedHooks" || name.Name == "KeyApprovedHookPrefix" {
				continue
			}
			lit, ok := spec.Values[i].(*ast.BasicLit)
			require.True(t, ok, "%s must be a string literal", name.Name)
			key, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)
			declared = append(declared, key)
		}
		return false
	})
	for _, opt := range Options {
		if opt.GitKey != "" {
			registered = append(registered, opt.GitKey)
		}
	}
	require.ElementsMatch(t, declared, registered)
}

// TestOptionsHaveValidGitKeys ensures all Options have a valid GitKey
// that matches the expected pattern.
func TestOptionsHaveValidGitKeys(t *testing.T) {
	t.Parallel()

	for _, opt := range Options {
		t.Run(opt.YAMLPath, func(t *testing.T) {
			t.Parallel()

			if opt.Section == SectionHooks {
				require.Empty(t, opt.GitKey)
				return
			}
			require.True(t, strings.HasPrefix(opt.GitKey, "stackit."),
				"Option %q GitKey %q must start with 'stackit.'", opt.YAMLPath, opt.GitKey)
		})
	}
}

// TestOptionsHaveDescriptions ensures all Options have descriptions.
func TestOptionsHaveDescriptions(t *testing.T) {
	t.Parallel()

	for _, opt := range Options {
		t.Run(opt.YAMLPath, func(t *testing.T) {
			t.Parallel()

			require.NotEmpty(t, opt.Description,
				"Option %q must have a Description", opt.YAMLPath)
		})
	}
}

// TestOptionsHaveYAMLPaths ensures all Options have valid YAML paths.
func TestOptionsHaveYAMLPaths(t *testing.T) {
	t.Parallel()

	for _, opt := range Options {
		require.NotEmpty(t, opt.YAMLPath, "Option with GitKey %q must have a YAMLPath", opt.GitKey)
		require.NotEmpty(t, opt.Section, "Option %q must have a Section", opt.YAMLPath)
	}
}
