package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ValueType is the representation used by the CLI and generated reference.
type ValueType string

const (
	String     ValueType = "string"
	Bool       ValueType = "bool"
	Int        ValueType = "int"
	StringList ValueType = "string[]"
)

// Binding adapts the typed GitConfig methods to text. Getters own fallback
// and merging, and setters retain their validation and normalization.
type Binding struct {
	Type ValueType
	// ItemName and Add describe the CLI operations available on submit lists.
	ItemName string
	Add      func(*GitConfig, string) error
	read     func(*GitConfig) string
	write    func(*GitConfig, string) (string, error)
	project  func(*ProjectConfig) any // nil when absent
}

func stringSetting[T ~string](get func(*GitConfig) T, set func(*GitConfig, T) error, project func(*ProjectConfig) string) Binding {
	return Binding{
		Type:  String,
		read:  func(c *GitConfig) string { return string(get(c)) },
		write: func(c *GitConfig, v string) (string, error) { return v, set(c, T(v)) },
		project: func(p *ProjectConfig) any {
			if v := project(p); v != "" {
				return v
			}
			return nil
		},
	}
}

func boolSetting(get func(*GitConfig) bool, set func(*GitConfig, bool) error, project func(*ProjectConfig) *bool) Binding {
	return Binding{
		Type: Bool,
		read: func(c *GitConfig) string { return strconv.FormatBool(get(c)) },
		write: func(c *GitConfig, v string) (string, error) {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return "", err
			}
			return strconv.FormatBool(b), set(c, b)
		},
		project: optional(project),
	}
}

func intSetting(get func(*GitConfig) int, set func(*GitConfig, int) error, project func(*ProjectConfig) *int) Binding {
	return Binding{
		Type: Int,
		read: func(c *GitConfig) string { return strconv.Itoa(get(c)) },
		write: func(c *GitConfig, v string) (string, error) {
			n, err := strconv.Atoi(v)
			if err != nil {
				return "", err
			}
			return strconv.Itoa(n), set(c, n)
		},
		project: optional(project),
	}
}

func optional[T any](get func(*ProjectConfig) *T) func(*ProjectConfig) any {
	return func(p *ProjectConfig) any {
		if v := get(p); v != nil {
			return *v
		}
		return nil
	}
}

func listSetting(get func(*GitConfig) []string, project func(*ProjectConfig) []string) Binding {
	return Binding{
		Type: StringList,
		read: func(c *GitConfig) string { return strings.Join(get(c), ", ") },
		project: func(p *ProjectConfig) any {
			if v := project(p); len(v) > 0 {
				return v
			}
			return nil
		},
	}
}

func submitListSetting(item string, get func(*GitConfig) []string, add func(*GitConfig, string) error, project func(*ProjectConfig) []string) Binding {
	binding := listSetting(get, project)
	binding.ItemName, binding.Add = item, add
	return binding
}

// CLIKey returns the personal option name, or "" for project-only settings.
func (o Option) CLIKey() string {
	return strings.TrimPrefix(o.GitKey, "stackit.")
}

// LookupOption only exposes registered personal keys to CLI operations.
func LookupOption(key string) (Option, bool) {
	for _, opt := range Options {
		if opt.GitKey != "" && opt.CLIKey() == key {
			return opt, true
		}
	}
	return Option{}, false
}

// Value returns the effective text before CLI placeholders are applied.
func (o Option) Value(c *GitConfig) string {
	if o.read == nil {
		return ""
	}
	return o.read(c)
}

// Source reports the highest-priority contributor, including for merged lists.
func (o Option) Source(c *GitConfig) string {
	if o.Type == StringList {
		if values, _ := c.store.GetAll(o.GitKey); len(values) > 0 {
			return "personal"
		}
	} else if c.store.Exists(o.GitKey) {
		return "personal"
	}
	if c.project != nil && o.project != nil && o.project(c.project) != nil {
		return "team"
	}
	return "default"
}

// Set applies a scalar override and returns its canonical text for confirmation.
func (o Option) Set(c *GitConfig, value string) (string, error) {
	key := o.CLIKey()
	if o.write == nil || key == "" {
		return "", fmt.Errorf("unknown configuration key: %s", key)
	}
	normalized, err := o.write(c, value)
	if err != nil {
		if _, ok := errors.AsType[*strconv.NumError](err); ok {
			want := "'true' or 'false'"
			if o.Type == Int {
				want = "a positive integer"
				if o.Min == 0 {
					want = "a non-negative integer"
				}
			}
			return "", fmt.Errorf("invalid value for %s: %s (must be %s)", key, value, want)
		}
		return "", fmt.Errorf("failed to set %s: %w", key, err)
	}
	return normalized, nil
}

// Unset removes a personal override. Additional trunks use trunks.clear.
func (o Option) Unset(c *GitConfig) error {
	if o.GitKey == "" || o.ClearOnly {
		return fmt.Errorf("unknown configuration key: %s", o.CLIKey())
	}
	return c.store.Unset(o.GitKey)
}

// Zero represents an omitted timeout or undo depth in YAML. In contrast,
// maxConcurrency is a pointer because an explicit zero selects auto-detection.
func nonzero(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}
