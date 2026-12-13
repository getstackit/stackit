package config

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/testhelpers"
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
			require.Greater(t, len(spec.Values), i, name.Name)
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

// Collect YAML leaves from ProjectConfig independently of the registry.
// Hook phase names are dynamic, so check their representative path separately.
func TestOptionProjectCoverage(t *testing.T) {
	t.Parallel()
	fields := map[string]reflect.Type{}
	var collect func(reflect.Type, string)
	collect = func(typ reflect.Type, prefix string) {
		for i := range typ.NumField() {
			field := typ.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
			path := prefix + name
			ft := field.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			switch {
			case ft.Kind() == reflect.Struct:
				collect(ft, path+".")
			case ft == reflect.TypeFor[HooksConfig]():
				fields[path+"."+PhasePostWorktreeCreate] = ft.Elem()
			default:
				fields[path] = ft
			}
		}
	}
	collect(reflect.TypeFor[ProjectConfig](), "")
	for _, opt := range Options {
		if opt.YAMLPath == "" {
			continue
		}
		require.Contains(t, fields, opt.YAMLPath)
		require.Equal(t, fields[opt.YAMLPath], reflect.TypeOf(opt.Default), opt.YAMLPath)
		if opt.GitKey != "" {
			require.NotNil(t, opt.project, opt.YAMLPath)
		}
		delete(fields, opt.YAMLPath)
	}
	require.Empty(t, fields, "YAML fields missing from Options")
}

func TestPersonalOptionBindings(t *testing.T) {
	t.Parallel()
	scene := testhelpers.NewSceneParallel(t, nil)
	removeDefaultConfig(t, scene.Dir)
	cfg, err := LoadGitConfig(scene.Dir)
	require.NoError(t, err)
	for _, opt := range Options {
		if opt.GitKey == "" {
			continue
		}
		key := opt.CLIKey()
		require.NotNil(t, opt.read, key)
		require.Equal(t, "default", opt.Source(cfg), key)
		if opt.Type == StringList {
			require.Nil(t, opt.write, key)
			require.Empty(t, opt.Value(cfg), key)
			continue
		}
		require.NotNil(t, opt.write, key)
		require.Equal(t, string(opt.Type), reflect.TypeOf(opt.Default).String(), key)
		require.Equal(t, fmt.Sprint(opt.Default), opt.Value(cfg), key)
		for _, value := range opt.ValidValues {
			_, err := opt.Set(cfg, value)
			require.NoError(t, err, key)
			require.Equal(t, value, opt.Value(cfg), key)
			require.NoError(t, opt.Unset(cfg))
		}
		if len(opt.ValidValues) > 0 || opt.Type == Bool || opt.Type == Int {
			_, err := opt.Set(cfg, "invalid")
			require.Error(t, err, key)
		}
		if opt.Type == Int {
			_, err := opt.Set(cfg, strconv.Itoa(opt.Min-1))
			require.Error(t, err, key)
		}
		require.False(t, cfg.store.Exists(opt.GitKey), key)
	}
}
