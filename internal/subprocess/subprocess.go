// Package subprocess runs child processes whose output is captured, without
// letting a process they leave behind block the caller.
package subprocess

import (
	"bytes"
	"errors"
	"os/exec"
	"time"
)

// waitDelay bounds how long to wait for a finished or killed subprocess's
// output pipes to close. Canceling a command kills only the direct child, so a
// process it started (the ssh behind a `git fetch`, the test runner behind a
// `sh -c`) can keep the pipes open, and Cmd.Run would block until it exits:
// the command times out but never returns (issue #1330).
const waitDelay = 10 * time.Second

// Run is cmd.Run for a command whose output is captured. It returns soon after
// the command ends or its context is canceled, even if a process the command
// started still holds the output pipes. That process is not killed.
func Run(cmd *exec.Cmd) error {
	return run(cmd, waitDelay)
}

// CombinedOutput is cmd.CombinedOutput with the guarantee of Run.
func CombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := Run(cmd)
	return out.Bytes(), err
}

func run(cmd *exec.Cmd, delay time.Duration) error {
	cmd.WaitDelay = delay
	err := cmd.Run()
	// ErrWaitDelay is reported only for a command that exited successfully, so
	// leaving a background process behind does not make it a failure.
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}
