package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/getstackit/stackit/formal/internal/replay"
)

// Each fixture must emit an execution the model can consume through completion.
func (c checker) replayWorktrees(model string, rows map[string]replay.Trace, cases []string) error {
	var traces []replay.Trace
	for _, name := range cases {
		row := rows[name]
		if len(row.Events) == 0 {
			return fmt.Errorf("missing worktree trace for %s", name)
		}
		row.Scenario = name[strings.LastIndex(name, "/")+1:]
		traces = append(traces, row)
	}
	if _, err := c.run(check{model: model, fault: "match", traces: traces}); err != nil {
		return err
	}
	// Reject both an incomplete execution and an extra operation after success.
	bad := traces[0]
	events := bad.Events
	for _, sequence := range [][]string{events[:len(events)-1], append(slices.Clone(events), events[0])} {
		bad.Events = sequence
		if _, err := c.run(check{model: model, fault: "corrupt", violation: allowed, traces: []replay.Trace{bad}}); err != nil {
			return err
		}
	}
	return nil
}
