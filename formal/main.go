// Command formal checks the bounded TLA+ models and replays Git fixtures.
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/getstackit/stackit/formal/internal/replay"
)

//go:embed *.tla *.cfg
var models embed.FS

const (
	progressProperty = "Progress"
	allowed          = "Allowed"
	witness          = "NoSuccessYet"
	noFault          = "none"
	restackModel     = "Restack"
	replayModel      = "Replay"
)

type check struct {
	model, fault, violation string
	traces                  []replay.Trace
}

func (c checker) run(test check) ([]byte, error) {
	fmt.Println(test.model, test.fault, test.violation)
	dir, err := os.MkdirTemp("", "stackit-tlc-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.CopyFS(dir, models); err != nil {
		return nil, err
	}
	if test.traces != nil {
		data, err := json.Marshal(test.traces)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "traces.json"), data, 0o600); err != nil {
			return nil, err
		}
	} else {
		cfg := test.model + ".cfg"
		config, err := models.ReadFile(cfg)
		if err != nil {
			return nil, err
		}
		config = fmt.Appendf(config, "\nCONSTANT Fault = %q\n", test.fault)
		if test.fault == noFault && test.violation != "" && test.violation != progressProperty {
			config = append(config, "INVARIANT "+test.violation+"\n"...)
		}
		if err := os.WriteFile(filepath.Join(dir, cfg), config, 0o600); err != nil {
			return nil, err
		}
	}

	args := append(slices.Clip(c.args), "-workers", "1", "-seed", "1", "-dumpTrace", "json", "trace.json", test.model)
	cmd := exec.Command(c.binary, args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		return nil, fmt.Errorf("start %s: %w", c.binary, err)
	}
	code := cmd.ProcessState.ExitCode()
	text := string(output)
	ok := code == 0 && strings.Contains(text, "No error has been found")
	if test.violation == progressProperty {
		ok = code == 13 && strings.Contains(text, "Temporal property Progress was violated.")
	} else if test.violation != "" {
		ok = code == 12 && strings.Contains(text, "Invariant "+test.violation+" is violated.")
	}
	if !ok {
		return nil, fmt.Errorf("unexpected %s result (exit %d)\n%s", c.binary, code, text)
	}
	for line := range strings.Lines(text) {
		if strings.Contains(line, "distinct states found") {
			fmt.Print(line)
		}
	}
	if test.traces == nil && test.fault != noFault && test.violation != progressProperty {
		return os.ReadFile(filepath.Join(dir, "trace.json"))
	}
	return nil, nil
}

func (c checker) restack() error {
	var cases []string
	for _, test := range []check{
		{model: restackModel, fault: noFault},
		{model: restackModel, fault: noFault, violation: witness},
		{model: restackModel, fault: "lateTip", violation: "KeepCommit"},
		{model: restackModel, fault: "noLease", violation: "KeepMetadata"},
		{model: restackModel, fault: "noRecheck", violation: "HoldDirty"},
		{model: restackModel, fault: "hardReset", violation: "KeepSave"},
	} {
		trace, err := c.run(test)
		if err != nil {
			return err
		}
		if trace != nil {
			name, err := replay.Fixture(trace)
			if err != nil {
				return err
			}
			cases = append(cases, name)
		}
	}
	rows, err := replay.Run("./internal/engine", append(cases, replay.Held))
	if err != nil {
		return err
	}
	var traces []replay.Trace
	for _, name := range slices.Sorted(maps.Keys(rows)) {
		traces = append(traces, rows[name])
	}
	// Independently corrupt the order and outcome of a held branch.
	child, lost := rows[replay.Held], rows[replay.Held]
	child.Events = append(slices.Clone(child.Events), "c")
	lost.Draft = new(false)
	for _, test := range []check{
		{model: replayModel, fault: "match", traces: traces},
		{model: replayModel, fault: "unexpected child", violation: allowed, traces: []replay.Trace{child}},
		{model: replayModel, fault: "lost edit", violation: allowed, traces: []replay.Trace{lost}},
	} {
		if _, err := c.run(test); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	os.Exit(checkAll())
}

func checkAll() int {
	reference := len(os.Args) > 1 && os.Args[1] == "--tlc"
	dir, err := os.MkdirTemp("", "stackit-formal-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	c, err := tools(reference, dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errChecksum) {
			return 1
		}
		return 75 // Trib retries unavailable tools.
	}
	checks := map[string]func() error{
		progressProperty:      c.progress,
		"AbortConflict":       c.abortConflict,
		"AbortRetry":          c.abortRetry,
		"AbortBranches":       c.abortBranches,
		"AbsorbIgnored":       c.absorbIgnored,
		"UndoIgnored":         c.undoIgnored,
		"UndoTransfer":        c.undoTransfer,
		"WorktreeGraph":       c.worktreeGraph,
		"ArchiveRecovery":     c.archiveRecovery,
		"Handoff":             c.handoff,
		"WorktreeCrash":       c.worktreeCrash,
		"PathRepair":          c.pathRepair,
		"UpgradeRecovery":     c.upgradeRecovery,
		"WorktreeConcurrency": c.worktreeConcurrency,
		"WorktreeUndo":        c.worktreeUndo,
		"UndoRetry":           c.undoRetry,
		"WorktreeCleanup":     c.worktreeCleanup,
		"AnchorRemoval":       c.anchorRemoval,
		"WorktreeLifecycle":   c.worktreeLifecycle,
		restackModel:          c.restack,
		"AnchorReplay":        c.anchorReplay,
		"Reservation":         c.reservation,
		"AbsorbStash":         c.absorbStash,
		"Metadata":            c.metadata,
		"Worktree":            c.worktree,
		"Checkout":            c.checkout,
		"CheckoutPaths":       c.checkoutPaths,
		"Ownership":           c.ownership,
	}
	checks["SplitSelection"] = c.splitSelection
	checks["WorktreeAbort"] = c.worktreeAbort
	checks["SubmoduleRecovery"] = c.submoduleRecovery
	names := os.Args[1:]
	if reference {
		names = names[1:]
	}
	if len(names) == 0 {
		names = slices.Sorted(maps.Keys(checks))
	}
	for _, name := range names {
		verify, ok := checks[name]
		if !ok {
			fmt.Fprintf(os.Stderr, "unknown model %q, choose from %v\n", name, slices.Sorted(maps.Keys(checks)))
			return 2
		}
		if err := verify(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return 0
}
