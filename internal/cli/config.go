package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui"
	configtui "github.com/getstackit/stackit/internal/tui/config"
	"github.com/getstackit/stackit/internal/tui/style"
)

const (
	valueNotSet = "(not set)"
	cmdReset    = "reset"
)

func loadCommandConfig(cmd *cobra.Command) (*config.GitConfig, error) {
	cwd, _ := cmd.Flags().GetString("cwd")
	runner := git.NewRunner(nil)
	if cwd != "" {
		runner = git.NewRunnerWithPath(cwd, nil)
	}
	root, err := runner.DiscoverRepoRoot()
	if err != nil {
		return nil, fmt.Errorf("not a git repository: %w", err)
	}
	cfg, err := config.LoadConfig(root)
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return cfg, nil
}

func displayConfigValue(value string) string {
	if value == "" {
		return valueNotSet
	}
	return value
}

// newConfigCmd creates the config command
func newConfigCmd() *cobra.Command {
	var listFlag bool

	cmd := &cobra.Command{
		Use:   "config",
		Short: "Get and set repository configuration",
		Long: `Get and set repository configuration values.

When run without subcommands, opens an interactive TUI for editing configuration.
Use --list to print all configuration values instead.

Examples:
  stackit config                    # Interactive TUI
  stackit config --list             # Print all config values
  stackit config get branch.pattern
  stackit config set branch.pattern "{username}/{date}/{message}"
  stackit config get submit.footer
  stackit config set submit.footer false`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, _ := cmd.Flags().GetString("cwd")
			// Get repo root
			runner := git.NewRunner(nil)
			if cwd != "" {
				runner = git.NewRunnerWithPath(cwd, nil)
			}
			repoRoot, err := runner.DiscoverRepoRoot()
			if err != nil {
				return fmt.Errorf("not a git repository: %w", err)
			}

			// If --list flag is set, or terminal is not interactive, show list
			if listFlag || !term.IsInteractive() {
				return printConfigList(repoRoot, cmd.OutOrStdout())
			}

			// Otherwise, show interactive TUI
			return configtui.TUIAction(repoRoot)
		},
	}

	cmd.Flags().BoolVarP(&listFlag, "list", "l", false, "Print all configuration values instead of opening interactive TUI")

	cmd.AddCommand(newConfigGetCmd())
	cmd.AddCommand(newConfigSetCmd())
	cmd.AddCommand(newConfigUnsetCmd())
	cmd.AddCommand(newConfigShowCmd())
	cmd.AddCommand(newConfigResetCmd())
	cmd.AddCommand(newConfigInitCmd())

	return cmd
}

// newConfigGetCmd creates the config get command
func newConfigGetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "get <key>",
		Short:        "Get a configuration value",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadCommandConfig(cmd)
			if err != nil {
				return err
			}
			opt, ok := config.LookupOption(args[0])
			if !ok {
				return fmt.Errorf("unknown configuration key: %s", args[0])
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), displayConfigValue(opt.Value(cfg)))
			return err
		},
	}

	return cmd
}

// newConfigSetCmd creates the config set command
func newConfigSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "set <key> <value>",
		Short:        "Set a configuration value",
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadCommandConfig(cmd)
			if err != nil {
				return err
			}
			key, value := args[0], args[1]
			splog := output.NewConsoleOutput(cmd.OutOrStdout(), false)
			// Multi-value operations have their own validation and messages.
			switch key {
			case config.YAMLPathTrunks + ".add":
				if err := cfg.AddTrunk(value); err != nil {
					return fmt.Errorf("failed to add trunk: %w", err)
				}
				splog.Info("Added '%s' to additional trunks", value)
			case config.YAMLPathTrunks + ".remove":
				if err := cfg.RemoveTrunk(value); err != nil {
					return fmt.Errorf("failed to remove trunk: %w", err)
				}
				splog.Info("Removed '%s' from additional trunks", value)
			case config.YAMLPathTrunks + ".clear":
				if err := cfg.ClearTrunks(); err != nil {
					return fmt.Errorf("failed to clear trunks: %w", err)
				}
				splog.Info("Cleared all personal additional trunks")
			case config.YAMLPathSubmitLabels + ".add":
				if err := cfg.AddSubmitLabel(value); err != nil {
					return fmt.Errorf("failed to add label: %w", err)
				}
				splog.Info("Added '%s' to default labels", value)
			case config.YAMLPathSubmitLabels + ".clear":
				if err := cfg.UnsetSubmitLabels(); err != nil {
					return fmt.Errorf("failed to clear labels: %w", err)
				}
				splog.Info("Cleared all personal default labels")
			case config.YAMLPathSubmitReviewers + ".add":
				if err := cfg.AddSubmitReviewer(value); err != nil {
					return fmt.Errorf("failed to add reviewer: %w", err)
				}
				splog.Info("Added '%s' to default reviewers", value)
			case config.YAMLPathSubmitReviewers + ".clear":
				if err := cfg.UnsetSubmitReviewers(); err != nil {
					return fmt.Errorf("failed to clear reviewers: %w", err)
				}
				splog.Info("Cleared all personal default reviewers")
			case config.YAMLPathSubmitAssignees + ".add":
				if err := cfg.AddSubmitAssignee(value); err != nil {
					return fmt.Errorf("failed to add assignee: %w", err)
				}
				splog.Info("Added '%s' to default assignees", value)
			case config.YAMLPathSubmitAssignees + ".clear":
				if err := cfg.UnsetSubmitAssignees(); err != nil {
					return fmt.Errorf("failed to clear assignees: %w", err)
				}
				splog.Info("Cleared all personal default assignees")
			default:
				opt, ok := config.LookupOption(key)
				if !ok {
					return fmt.Errorf("unknown configuration key: %s", key)
				}
				normalized, err := opt.Set(cfg, value)
				if err != nil {
					return err
				}
				splog.Info("Set %s to: %s", key, normalized)
			}
			return nil
		},
	}

	return cmd
}

// newConfigUnsetCmd creates the config unset command
func newConfigUnsetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "unset <key>",
		Short: "Remove a personal configuration value (reverts to team/default)",
		Long: `Remove a personal configuration value, reverting to the team project config or default.

This removes your personal override for a setting, allowing the team default
(from .stackit.yaml) or the built-in default to take effect.

Examples:
  stackit config unset branch.pattern     # Revert to team/default pattern
  stackit config unset merge.method       # Revert to team/default merge method
  stackit config unset submit.footer      # Revert to team/default footer setting`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadCommandConfig(cmd)
			if err != nil {
				return err
			}
			opt, ok := config.LookupOption(args[0])
			if !ok || opt.ClearOnly {
				return fmt.Errorf("unknown configuration key: %s", args[0])
			}
			if err := opt.Unset(cfg); err != nil {
				return fmt.Errorf("failed to unset %s: %w", args[0], err)
			}
			splog := output.NewConsoleOutput(cmd.OutOrStdout(), false)
			splog.Info("Unset %s (now using: %s)", args[0], displayConfigValue(opt.Value(cfg)))
			return nil
		},
	}

	return cmd
}

// newConfigShowCmd creates the config show command
func newConfigShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show all configuration values with their sources",
		Long: `Show all configuration values with their sources (personal, team, or default).

This helps debug configuration by showing where each value comes from in the
layered configuration system:
  - personal: Set in your local git config (.git/config)
  - team:     Set in the project file (.stackit.yaml)
  - default:  Built-in default value`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, _ := cmd.Flags().GetString("cwd")
			runner := git.NewRunner(nil)
			if cwd != "" {
				runner = git.NewRunnerWithPath(cwd, nil)
			}
			repoRoot, err := runner.DiscoverRepoRoot()
			if err != nil {
				return fmt.Errorf("not a git repository: %w", err)
			}

			return showConfigWithSources(repoRoot, cmd.OutOrStdout())
		},
	}

	return cmd
}

// newConfigResetCmd creates the config reset command
func newConfigResetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   cmdReset,
		Short: "Reset all personal configuration overrides",
		Long: `Reset all personal configuration overrides, reverting to team project config or defaults.

This removes all your personal stackit settings from .git/config, allowing the team
defaults (from .stackit.yaml) or built-in defaults to take effect.

Use with caution - this will clear all personal configuration including:
  - trunk and additional trunks
  - branch pattern
  - submit footer
  - merge method
  - CI command and timeout
  - worktree settings
  - approved hooks
  - and all other personal overrides`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadCommandConfig(cmd)
			if err != nil {
				return err
			}

			// Confirm with user if interactive
			if term.IsInteractive() {
				confirmed, err := tui.PromptConfirm("This will remove all personal configuration overrides. Continue?", false)
				if err != nil {
					return err
				}
				if !confirmed {
					return errors.New("reset canceled")
				}
			}

			if err := cfg.ResetAllPersonal(); err != nil {
				return fmt.Errorf("failed to reset config: %w", err)
			}

			splog := output.NewConsoleOutput(cmd.OutOrStdout(), false)
			splog.Info("Reset all personal configuration overrides")
			splog.Info("Run 'stackit config show' to see current effective values")
			return nil
		},
	}

	return cmd
}

// newConfigInitCmd creates the config init command
func newConfigInitCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create an example .stackit.yaml with documented options",
		Long: `Create a .stackit.yaml file with all available configuration options.

The generated file contains commented examples for all team-shared settings.
Uncomment and modify the options you want to use.

If .stackit.yaml already exists, use --force to overwrite it.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, _ := cmd.Flags().GetString("cwd")
			runner := git.NewRunner(nil)
			if cwd != "" {
				runner = git.NewRunnerWithPath(cwd, nil)
			}
			repoRoot, err := runner.DiscoverRepoRoot()
			if err != nil {
				return fmt.Errorf("not a git repository: %w", err)
			}

			configPath := filepath.Join(repoRoot, ".stackit.yaml")

			// Check if file already exists
			if _, err := os.Stat(configPath); err == nil {
				if !force {
					return errors.New(".stackit.yaml already exists; use --force to overwrite")
				}
			}

			// Write the template
			template := config.GenerateConfigTemplate()
			if err := os.WriteFile(configPath, []byte(template), 0600); err != nil {
				return fmt.Errorf("failed to write .stackit.yaml: %w", err)
			}

			splog := output.NewConsoleOutput(cmd.OutOrStdout(), false)
			splog.Info("Created .stackit.yaml with documented configuration options")
			splog.Info("Edit the file to customize team settings, then commit it to share with your team")
			return nil
		},
	}

	cmd.Flags().BoolVarP(&force, "force", "f", false, "Overwrite existing .stackit.yaml")
	return cmd
}

// configSource represents where a config value comes from
type configSource string

const (
	sourcePersonal configSource = "personal"
	sourceTeam     configSource = "team"
	sourceDefault  configSource = "default"
)

// showConfigWithSources displays all config values with their sources
func showConfigWithSources(repoRoot string, w io.Writer) error {
	// Load both git config and project config separately to determine sources
	store := git.NewConfigStore(repoRoot)
	projectCfg, _ := config.LoadProjectConfig(repoRoot)

	// Helper to format value and source
	formatLine := func(key, value string, source configSource) {
		sourceColor := style.ColorDim(fmt.Sprintf("(%s)", source))
		_, _ = fmt.Fprintf(w, "  %-20s = %-30s %s\n", key, value, sourceColor)
	}

	// Helper to determine source for string values
	getStringSource := func(gitKey string, hasProject bool) configSource {
		if val, _ := store.Get(gitKey); val != "" {
			return sourcePersonal
		}
		if hasProject {
			return sourceTeam
		}
		return sourceDefault
	}

	// Helper to determine source for bool values
	getBoolSource := func(gitKey string, hasProject bool) configSource {
		if store.Exists(gitKey) {
			return sourcePersonal
		}
		if hasProject {
			return sourceTeam
		}
		return sourceDefault
	}

	// Helper to determine source for int values
	getIntSource := func(gitKey string, hasProject bool) configSource {
		if store.Exists(gitKey) {
			return sourcePersonal
		}
		if hasProject {
			return sourceTeam
		}
		return sourceDefault
	}

	// Load config to get effective values
	cfg, err := config.LoadConfig(repoRoot)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	_, _ = fmt.Fprintln(w, "Configuration values with sources:")
	_, _ = fmt.Fprintln(w, "")

	// trunk
	trunkSource := getStringSource(config.KeyTrunk, projectCfg != nil && projectCfg.HasTrunk())
	formatLine("trunk", cfg.Trunk(), trunkSource)

	// additional trunks (merged from git config and project config)
	allTrunks := cfg.AllTrunks()
	if len(allTrunks) > 1 {
		additionalTrunks := allTrunks[1:] // Skip primary trunk
		// Determine source - if any are in git config, mark as personal; if in project, mark as team
		trunksFromGit, _ := store.GetAll(config.KeyTrunks)
		var trunksSource configSource
		switch {
		case len(trunksFromGit) > 0:
			trunksSource = sourcePersonal
		case projectCfg != nil && projectCfg.HasTrunks():
			trunksSource = sourceTeam
		default:
			trunksSource = sourceDefault
		}
		formatLine("trunks", strings.Join(additionalTrunks, ", "), trunksSource)
	}

	// branch.pattern
	patternSource := getStringSource(config.KeyBranchPattern, projectCfg != nil && projectCfg.HasBranchPattern())
	formatLine("branch.pattern", cfg.BranchNamePattern(), patternSource)

	// stack.shape
	stackShapeSource := getStringSource(config.KeyStackShape, projectCfg != nil && projectCfg.HasStackShape())
	formatLine(config.YAMLPathStackShape, cfg.StackShape(), stackShapeSource)

	// submit.footer
	footerSource := getBoolSource(config.KeySubmitFooter, projectCfg != nil && projectCfg.HasSubmitFooter())
	formatLine("submit.footer", strconv.FormatBool(cfg.SubmitFooter()), footerSource)

	// submit.draft
	draftSource := getBoolSource(config.KeySubmitDraft, projectCfg != nil && projectCfg.HasSubmitDraft())
	formatLine("submit.draft", strconv.FormatBool(cfg.SubmitDraft()), draftSource)

	// github.stack
	githubStackSource := getBoolSource(config.KeyGitHubStack, projectCfg != nil && projectCfg.HasGitHubStack())
	formatLine(config.YAMLPathGitHubStack, strconv.FormatBool(cfg.GitHubStack()), githubStackSource)

	// submit.web
	webSource := getStringSource(config.KeySubmitWeb, projectCfg != nil && projectCfg.HasSubmitWeb())
	formatLine("submit.web", cfg.SubmitWeb(), webSource)

	// submit.labels
	labels := cfg.SubmitLabels()
	labelsValue := valueNotSet
	if len(labels) > 0 {
		labelsValue = strings.Join(labels, ", ")
	}
	labelsFromGit, _ := store.GetAll(config.KeySubmitLabels)
	var labelsSource configSource
	switch {
	case len(labelsFromGit) > 0:
		labelsSource = sourcePersonal
	case projectCfg != nil && projectCfg.HasSubmitLabels():
		labelsSource = sourceTeam
	default:
		labelsSource = sourceDefault
	}
	formatLine("submit.labels", labelsValue, labelsSource)

	// submit.reviewers
	reviewers := cfg.SubmitReviewers()
	reviewersValue := valueNotSet
	if len(reviewers) > 0 {
		reviewersValue = strings.Join(reviewers, ", ")
	}
	reviewersFromGit, _ := store.GetAll(config.KeySubmitReviewers)
	var reviewersSource configSource
	switch {
	case len(reviewersFromGit) > 0:
		reviewersSource = sourcePersonal
	case projectCfg != nil && projectCfg.HasSubmitReviewers():
		reviewersSource = sourceTeam
	default:
		reviewersSource = sourceDefault
	}
	formatLine("submit.reviewers", reviewersValue, reviewersSource)

	// submit.assignees
	assignees := cfg.SubmitAssignees()
	assigneesValue := valueNotSet
	if len(assignees) > 0 {
		assigneesValue = strings.Join(assignees, ", ")
	}
	assigneesFromGit, _ := store.GetAll(config.KeySubmitAssignees)
	var assigneesSource configSource
	switch {
	case len(assigneesFromGit) > 0:
		assigneesSource = sourcePersonal
	case projectCfg != nil && projectCfg.HasSubmitAssignees():
		assigneesSource = sourceTeam
	default:
		assigneesSource = sourceDefault
	}
	formatLine("submit.assignees", assigneesValue, assigneesSource)

	// merge.method
	mergeMethod := string(cfg.MergeMethod())
	if mergeMethod == "" {
		mergeMethod = valueNotSet
	}
	mergeSource := getStringSource(config.KeyMergeMethod, projectCfg != nil && projectCfg.HasMergeMethod())
	formatLine(config.YAMLPathMergeMethod, mergeMethod, mergeSource)

	// ci.command
	ciCmd := cfg.CICommand()
	if ciCmd == "" {
		ciCmd = valueNotSet
	}
	ciCmdSource := getStringSource(config.KeyCICommand, projectCfg != nil && projectCfg.HasCICommand())
	formatLine(config.YAMLPathCICommand, ciCmd, ciCmdSource)

	// ci.timeout
	ciTimeoutSource := getIntSource(config.KeyCITimeout, projectCfg != nil && projectCfg.HasCITimeout())
	formatLine("ci.timeout", strconv.Itoa(cfg.CITimeout()), ciTimeoutSource)

	// undo.depth
	undoSource := getIntSource(config.KeyUndoDepth, projectCfg != nil && projectCfg.HasUndoDepth())
	formatLine("undo.depth", strconv.Itoa(cfg.UndoStackDepth()), undoSource)

	// undo.enabled
	undoEnabledSource := getBoolSource(config.KeyUndoEnabled, projectCfg != nil && projectCfg.HasUndoEnabled())
	formatLine("undo.enabled", strconv.FormatBool(cfg.UndoEnabled()), undoEnabledSource)

	// worktree.basePath
	basePath := cfg.WorktreeBasePath()
	if basePath == "" {
		basePath = valueNotSet
	}
	basePathSource := getStringSource(config.KeyWorktreeBasePath, projectCfg != nil && projectCfg.HasWorktreeBasePath())
	formatLine(config.YAMLPathWorktreeBasePath, basePath, basePathSource)

	// worktree.autoClean
	autoCleanSource := getBoolSource(config.KeyWorktreeAutoClean, projectCfg != nil && projectCfg.HasWorktreeAutoClean())
	formatLine("worktree.autoClean", strconv.FormatBool(cfg.WorktreeAutoClean()), autoCleanSource)

	// split.hunkSelector
	hunkSource := getStringSource(config.KeySplitHunkSelector, projectCfg != nil && projectCfg.HasSplitHunkSelector())
	formatLine("split.hunkSelector", cfg.SplitHunkSelector(), hunkSource)

	// maxConcurrency
	maxConcurrencySource := getIntSource(config.KeyMaxConcurrency, projectCfg != nil && projectCfg.HasMaxConcurrency())
	formatLine("maxConcurrency", strconv.Itoa(cfg.MaxConcurrency()), maxConcurrencySource)

	// navigation.when
	navWhenSource := getStringSource(config.KeyNavigationWhen, projectCfg != nil && projectCfg.HasNavigationWhen())
	formatLine("navigation.when", cfg.NavigationWhen(), navWhenSource)

	// navigation.marker
	navMarkerSource := getStringSource(config.KeyNavigationMarker, projectCfg != nil && projectCfg.HasNavigationMarker())
	formatLine("navigation.marker", cfg.NavigationMarker(), navMarkerSource)

	// navigation.location
	navLocationSource := getStringSource(config.KeyNavigationLocation, projectCfg != nil && projectCfg.HasNavigationLocation())
	formatLine("navigation.location", cfg.NavigationLocation(), navLocationSource)

	// navigation.showMerged
	navShowMergedSource := getBoolSource(config.KeyNavigationShowMerged, projectCfg != nil && projectCfg.HasNavigationShowMerged())
	formatLine("navigation.showMerged", strconv.FormatBool(cfg.NavigationShowMerged()), navShowMergedSource)

	// approved hooks (personal only, no team fallback)
	approvedHooks := cfg.ApprovedHooks(config.PhasePostWorktreeCreate)
	if len(approvedHooks) > 0 {
		formatLine("hooks.approved", strings.Join(approvedHooks, ", "), sourcePersonal)
	} else {
		formatLine("hooks.approved", valueNotSet, sourceDefault)
	}

	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Sources: personal = .git/config, team = .stackit.yaml, default = built-in")

	return nil
}
