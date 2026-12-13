package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/term"
	"github.com/getstackit/stackit/internal/tui"
	configtui "github.com/getstackit/stackit/internal/tui/config"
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
			cfg, err := loadCommandConfig(cmd)
			if err != nil {
				return err
			}
			showConfigWithSources(cfg, cmd.OutOrStdout())
			return nil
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
