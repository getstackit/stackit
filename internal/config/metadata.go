package config

import "github.com/getstackit/stackit/internal/github"

// Option describes a single configuration option across storage, the CLI and documentation.
type Option struct {
	Binding
	// Min is the minimum integer accepted by config set.
	Min int
	// OmitEmpty hides empty values from the overview.
	OmitEmpty bool
	// ClearOnly requires the dedicated .clear operation instead of unset.
	ClearOnly bool
	// YAMLPath is the path in the YAML config file, empty for personal-only settings.
	YAMLPath string
	// GitKey names the personal override cleared by reset. Empty for project-only settings.
	GitKey string
	// Description is a human-readable description of the option
	Description string
	// Default is the default value (nil if no default)
	Default any
	// ValidValues lists allowed values for enum-type options (nil if any value allowed)
	ValidValues []string
	// Example supplies a template value for an unset default or list.
	Example string
	// CLIExample overrides the template example for a single CLI argument.
	CLIExample string
	// Section groups related options together in the generated template
	Section string
	// Comment provides additional context in the template (e.g., "Placeholders: {username}, {date}")
	Comment string
}

// Section defines a group of related options for documentation and templates.
type Section struct {
	// Name is the internal identifier (matches Option.Section)
	Name string
	// Title is the display title for templates (empty = no header comment)
	Title string
	// DocsTitle is the display title for documentation (empty = skip in docs)
	DocsTitle string
}

// Sections defines the ordering and titles for config sections.
// This is the single source of truth for section organization.
var Sections = []Section{
	{Name: SectionTrunk, Title: "", DocsTitle: "Trunk branches"},
	{Name: SectionBranch, Title: "Branch naming pattern", DocsTitle: "Branch naming"},
	{Name: SectionStack, Title: "Stack topology", DocsTitle: "Stack topology"},
	{Name: SectionSubmit, Title: "PR submission settings", DocsTitle: "PR submission"},
	{Name: SectionGitHub, Title: "GitHub integration", DocsTitle: "GitHub integration"},
	{Name: SectionMerge, Title: "Merge method: squash, merge, rebase", DocsTitle: "Merge settings"},
	{Name: SectionCI, Title: "CI validation", DocsTitle: "CI validation"},
	{Name: SectionUndo, Title: "Undo history", DocsTitle: "Other settings"},
	{Name: SectionWorktree, Title: "Worktree settings", DocsTitle: "Worktree settings"},
	{Name: SectionSplit, Title: "Split command", DocsTitle: "Split command"},
	{Name: SectionConcurrency, Title: "Concurrency", DocsTitle: ""}, // grouped with "Other settings"
	{Name: SectionNavigation, Title: "PR navigation display", DocsTitle: "PR navigation"},
	{Name: SectionHooks, Title: "Post-worktree-create hooks (require approval on first run)", DocsTitle: ""},
}

// Options is the registry of all configuration options.
// This is the single source of truth for all config keys and their metadata.
var Options = []Option{
	// Trunk section
	{
		YAMLPath: YAMLPathTrunk,
		Binding: stringSetting((*GitConfig).Trunk, (*GitConfig).SetTrunk,
			func(p *ProjectConfig) string { return p.Trunk }),
		GitKey:      KeyTrunk,
		Description: "Primary trunk branch",
		Default:     DefaultTrunk,
		Section:     SectionTrunk,
	},
	{
		YAMLPath:  YAMLPathTrunks,
		OmitEmpty: true,
		ClearOnly: true,
		Binding: listSetting(func(c *GitConfig) []string { return c.AllTrunks()[1:] },
			func(p *ProjectConfig) []string { return p.Trunks }),
		GitKey:      KeyTrunks,
		Description: "Additional trunk branches (e.g., release branches)",
		Default:     []string{},
		Example:     "develop, release",
		Section:     SectionTrunk,
	},

	// Branch section
	{
		YAMLPath: YAMLPathBranchPattern,
		Binding: stringSetting((*GitConfig).BranchNamePattern, (*GitConfig).SetBranchNamePattern,
			func(p *ProjectConfig) string { return p.Branch.Pattern }),
		GitKey:      KeyBranchPattern,
		Description: "Branch naming pattern",
		Comment:     "Placeholders: {username}, {date}, {message}, {scope}",
		Default:     DefaultBranchPattern.String(),
		Section:     SectionBranch,
	},
	{
		YAMLPath: YAMLPathStackShape,
		Binding: stringSetting((*GitConfig).StackShape, (*GitConfig).SetStackShape,
			func(p *ProjectConfig) string { return p.Stack.Shape }),
		GitKey:      KeyStackShape,
		Description: "tree or linear (linear prevents forks below non-trunk branches)",
		Default:     StackShapeTree,
		ValidValues: ValidStackShapes,
		Section:     SectionStack,
	},

	// Submit section
	{
		YAMLPath: YAMLPathSubmitFooter,
		Binding: boolSetting((*GitConfig).SubmitFooter, (*GitConfig).SetSubmitFooter,
			func(p *ProjectConfig) *bool { return p.Submit.Footer }),
		GitKey:      KeySubmitFooter,
		Description: "Include navigation footer",
		Default:     DefaultSubmitFooter,
		Section:     SectionSubmit,
	},
	{
		YAMLPath: YAMLPathSubmitDraft,
		Binding: boolSetting((*GitConfig).SubmitDraft, (*GitConfig).SetSubmitDraft,
			func(p *ProjectConfig) *bool { return p.Submit.Draft }),
		GitKey:      KeySubmitDraft,
		Description: "Create as draft",
		Default:     DefaultSubmitDraft,
		Section:     SectionSubmit,
	},
	{
		YAMLPath: YAMLPathSubmitWeb,
		Binding: stringSetting((*GitConfig).SubmitWeb, (*GitConfig).SetSubmitWeb,
			func(p *ProjectConfig) string { return p.Submit.Web }),
		GitKey:      KeySubmitWeb,
		Description: "Open in browser: always, created, never",
		Default:     DefaultSubmitWeb,
		ValidValues: ValidSubmitWeb,
		Section:     SectionSubmit,
	},
	{
		YAMLPath: YAMLPathSubmitLabels,
		Binding: submitListSetting("label", (*GitConfig).SubmitLabels, (*GitConfig).AddSubmitLabel,
			func(p *ProjectConfig) []string { return p.Submit.Labels }),
		GitKey:      KeySubmitLabels,
		CLIExample:  "needs-review",
		Description: "Default labels",
		Default:     []string{},
		Section:     SectionSubmit,
	},
	{
		YAMLPath: YAMLPathSubmitReviewers,
		Binding: submitListSetting("reviewer", (*GitConfig).SubmitReviewers, (*GitConfig).AddSubmitReviewer,
			func(p *ProjectConfig) []string { return p.Submit.Reviewers }),
		GitKey:      KeySubmitReviewers,
		CLIExample:  "teammate1",
		Description: "Default reviewers",
		Default:     []string{},
		Section:     SectionSubmit,
	},
	{
		YAMLPath: YAMLPathSubmitAssignees,
		Binding: submitListSetting("assignee", (*GitConfig).SubmitAssignees, (*GitConfig).AddSubmitAssignee,
			func(p *ProjectConfig) []string { return p.Submit.Assignees }),
		GitKey:      KeySubmitAssignees,
		CLIExample:  "octocat",
		Description: "Default assignees",
		Default:     []string{},
		Section:     SectionSubmit,
	},

	// GitHub integration section
	{
		YAMLPath: YAMLPathGitHubStack,
		Binding: boolSetting((*GitConfig).GitHubStack, (*GitConfig).SetGitHubStack,
			func(p *ProjectConfig) *bool { return p.GitHub.Stack }),
		GitKey:      KeyGitHubStack,
		Description: "Sync native Stack metadata for eligible linear PR chains",
		Default:     DefaultGitHubStack,
		Section:     SectionGitHub,
	},

	// Merge section
	{
		YAMLPath: YAMLPathMergeMethod,
		Binding: stringSetting((*GitConfig).MergeMethod, (*GitConfig).SetMergeMethod,
			func(p *ProjectConfig) string { return p.Merge.Method }),
		GitKey:      KeyMergeMethod,
		Description: "Merge method: squash, merge, rebase",
		ValidValues: ValidMergeMethods,
		Default:     "",
		Example:     string(github.MergeMethodSquash),
		Section:     SectionMerge,
	},

	// CI section
	{
		YAMLPath: YAMLPathCICommand,
		Binding: stringSetting((*GitConfig).CICommand, (*GitConfig).SetCICommand,
			func(p *ProjectConfig) string { return p.CI.Command }),
		GitKey:      KeyCICommand,
		Description: "Command to run",
		Default:     "",
		Example:     ciCommandExample,
		Section:     SectionCI,
	},
	{
		YAMLPath: YAMLPathCITimeout,
		Min:      1,
		Binding: intSetting((*GitConfig).CITimeout, (*GitConfig).SetCITimeout,
			func(p *ProjectConfig) *int { return nonzero(p.CI.Timeout) }),
		GitKey:      KeyCITimeout,
		Description: "Timeout in seconds",
		Default:     DefaultCITimeout,
		Section:     SectionCI,
	},

	// Undo section
	{
		YAMLPath: YAMLPathUndoDepth,
		Min:      1,
		Binding: intSetting((*GitConfig).UndoStackDepth, (*GitConfig).SetUndoStackDepth,
			func(p *ProjectConfig) *int { return nonzero(p.Undo.Depth) }),
		GitKey:      KeyUndoDepth,
		Description: "Max snapshots",
		Default:     DefaultUndoDepth,
		Section:     SectionUndo,
	},
	{
		YAMLPath: YAMLPathUndoEnabled,
		Binding: boolSetting((*GitConfig).UndoEnabled, (*GitConfig).SetUndoEnabled,
			func(p *ProjectConfig) *bool { return p.Undo.Enabled }),
		GitKey:      KeyUndoEnabled,
		Description: "Take snapshots before mutations (set false to skip undo overhead)",
		Default:     DefaultUndoEnabled,
		Section:     SectionUndo,
	},

	// Worktree section
	{
		YAMLPath: YAMLPathWorktreeBasePath,
		Binding: stringSetting((*GitConfig).WorktreeBasePath, (*GitConfig).SetWorktreeBasePath,
			func(p *ProjectConfig) string { return p.Worktree.BasePath }),
		GitKey:      KeyWorktreeBasePath,
		CLIExample:  "../worktrees",
		Description: "Base directory (empty = auto)",
		Default:     "",
		Section:     SectionWorktree,
	},
	{
		YAMLPath: YAMLPathWorktreeAutoClean,
		Binding: boolSetting((*GitConfig).WorktreeAutoClean, (*GitConfig).SetWorktreeAutoClean,
			func(p *ProjectConfig) *bool { return p.Worktree.AutoClean }),
		GitKey:      KeyWorktreeAutoClean,
		Description: "Clean during sync",
		Default:     DefaultWorktreeAutoClean,
		Section:     SectionWorktree,
	},

	// Split section
	{
		YAMLPath: YAMLPathSplitHunkSelector,
		Binding: stringSetting((*GitConfig).SplitHunkSelector, (*GitConfig).SetSplitHunkSelector,
			func(p *ProjectConfig) string { return p.Split.HunkSelector }),
		GitKey:      KeySplitHunkSelector,
		Description: "tui or git",
		Default:     DefaultSplitHunkSelector,
		ValidValues: ValidHunkSelectors,
		Section:     SectionSplit,
	},

	// Concurrency (top-level)
	{
		YAMLPath: YAMLPathMaxConcurrency,
		Binding: intSetting((*GitConfig).MaxConcurrency, (*GitConfig).SetMaxConcurrency,
			func(p *ProjectConfig) *int { return p.MaxConcurrency }),
		GitKey:      KeyMaxConcurrency,
		Description: "0 = auto-detect",
		Default:     DefaultMaxConcurrency,
		Section:     SectionConcurrency,
	},

	// Navigation section
	{
		YAMLPath: YAMLPathNavigationWhen,
		Binding: stringSetting((*GitConfig).NavigationWhen, (*GitConfig).SetNavigationWhen,
			func(p *ProjectConfig) string { return p.Navigation.When }),
		GitKey:      KeyNavigationWhen,
		Description: "always, never, multiple",
		Default:     DefaultNavigationWhen,
		ValidValues: ValidNavigationWhen,
		Section:     SectionNavigation,
	},
	{
		YAMLPath: YAMLPathNavigationLocation,
		Binding: stringSetting((*GitConfig).NavigationLocation, (*GitConfig).SetNavigationLocation,
			func(p *ProjectConfig) string { return p.Navigation.Location }),
		GitKey:      KeyNavigationLocation,
		Description: "body, comment, none",
		Default:     DefaultNavigationLocation,
		ValidValues: ValidNavigationLocation,
		Section:     SectionNavigation,
	},
	{
		YAMLPath: YAMLPathNavigationMarker,
		Binding: stringSetting((*GitConfig).NavigationMarker, (*GitConfig).SetNavigationMarker,
			func(p *ProjectConfig) string { return p.Navigation.Marker }),
		GitKey:      KeyNavigationMarker,
		Description: "Current branch marker",
		Default:     DefaultNavigationMarker,
		Section:     SectionNavigation,
	},
	{
		YAMLPath: YAMLPathNavigationShowMerged,
		Binding: boolSetting((*GitConfig).NavigationShowMerged, (*GitConfig).SetNavigationShowMerged,
			func(p *ProjectConfig) *bool { return p.Navigation.ShowMerged }),
		GitKey:      KeyNavigationShowMerged,
		Description: "Show merged history",
		Default:     DefaultNavigationShowMerged,
		Section:     SectionNavigation,
	},

	// Hook commands belong to the project. Personal approvals are separate
	// per-phase state, never a writable override of a command.
	{
		YAMLPath:    YAMLPathHooksPostWorktree,
		Binding:     Binding{Type: StringList},
		Description: "Commands to run after creating a worktree",
		Default:     []string{},
		Example:     "npm install, mise install",
		Section:     SectionHooks,
	},
}

// GetOptionsForSection returns all options belonging to the given section.
func GetOptionsForSection(section string) []Option {
	var opts []Option
	for _, opt := range Options {
		if opt.Section == section {
			opts = append(opts, opt)
		}
	}
	return opts
}
