package cli

import (
	"fmt"
	"io"
	"iter"
	"strings"

	"github.com/getstackit/stackit/internal/config"
	"github.com/getstackit/stackit/internal/output"
	"github.com/getstackit/stackit/internal/tui/style"
)

// Both overviews use the same keys, order and empty-value policy. Only show
// needs the extra Git lookups to attribute merged values to their sources.
func configValues(cfg *config.GitConfig) iter.Seq2[config.Option, string] {
	return func(yield func(config.Option, string) bool) {
		for _, opt := range config.Options {
			if opt.CLIKey() == "" {
				continue
			}
			value := opt.Value(cfg)
			if opt.OmitEmpty && value == "" {
				continue
			}
			if !yield(opt, displayConfigValue(value)) {
				return
			}
		}
	}
}

func printConfigList(repoRoot string, writer io.Writer) error {
	cfg, err := config.LoadConfig(repoRoot)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	out := output.NewConsoleOutput(writer, false)
	var lines []string
	for opt, value := range configValues(cfg) {
		lines = append(lines, fmt.Sprintf("%s: %s", output.Cyan(opt.CLIKey()), value))
	}
	out.Print(strings.Join(lines, "\n"))
	out.Newline()
	return nil
}

func showConfigWithSources(cfg *config.GitConfig, w io.Writer) {
	formatLine := func(key, value, source string) {
		sourceColor := style.ColorDim(fmt.Sprintf("(%s)", source))
		_, _ = fmt.Fprintf(w, "  %-20s = %-30s %s\n", key, value, sourceColor)
	}

	_, _ = fmt.Fprintln(w, "Configuration values with sources:")
	_, _ = fmt.Fprintln(w)
	for opt, value := range configValues(cfg) {
		formatLine(opt.CLIKey(), value, opt.Source(cfg))
	}

	// Approvals are personal state, independent of the project's hook commands.
	approved := cfg.ApprovedHooks(config.PhasePostWorktreeCreate)
	if len(approved) > 0 {
		formatLine("hooks.approved", strings.Join(approved, ", "), "personal")
	} else {
		formatLine("hooks.approved", valueNotSet, "default")
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, "Sources: personal = .git/config, team = .stackit.yaml, default = built-in")
}
