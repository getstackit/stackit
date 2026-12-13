package git

import (
	"context"

	"github.com/getstackit/stackit/internal/term"
)

// CommitOptions contains options for creating a commit
type CommitOptions struct {
	Quiet       bool // suppress the Git summary when the caller reports the change
	Message     string
	Amend       bool
	NoEdit      bool
	Edit        bool
	Verbose     int
	ResetAuthor bool
	NoVerify    bool
}

func (r *runner) CommitWithOptions(ctx context.Context, opts CommitOptions) error {
	args := []string{"commit"}

	if opts.Quiet {
		args = append(args, "--quiet")
	}
	if opts.Amend {
		args = append(args, "--amend")
	}

	if opts.NoVerify {
		args = append(args, "--no-verify")
	}

	if opts.ResetAuthor {
		args = append(args, "--reset-author")
	}

	if opts.Verbose > 0 {
		args = append(args, "-v")
	}

	if opts.Message != "" {
		args = append(args, "-m", opts.Message)
	}

	if opts.NoEdit {
		args = append(args, "--no-edit")
	} else if opts.Edit {
		// Only add -e if explicitly requested (git opens editor by default if no message)
		args = append(args, "-e")
	}
	// If we're in non-interactive mode, or if we have a message and aren't explicitly editing,
	// use the streaming runner to show hook output while capturing for error handling.
	if !term.IsInteractive() || (opts.Message != "" && !opts.Edit) || (opts.Amend && opts.NoEdit) {
		c := gitCommand(args...)
		c.output = outputStream
		_, err := r.exec(ctx, c)
		if err != nil {
			return err
		}
		return nil
	}

	err := r.RunInteractive(ctx, args...)
	if err != nil {
		return err
	}
	return nil
}

func (r *runner) Commit(ctx context.Context, message string, verbose int, noVerify bool) error {
	return r.CommitWithOptions(ctx, CommitOptions{
		Message:  message,
		Verbose:  verbose,
		NoVerify: noVerify,
	})
}

func (r *runner) CommitAmendNoEdit(ctx context.Context) error {
	_, err := r.Run(ctx, "commit", "-a", "--amend", "--no-edit", "--no-verify")
	if err != nil {
		return err
	}
	return nil
}
