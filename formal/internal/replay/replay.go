// Package replay connects TLC restack counterexamples to the engine's Git fixtures.
package replay

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const (
	blobs = "TestValidatedRestackBatchesBlobsAndChecksRefs"
	save  = "TestSaveDuringPreparedRestack"
	// Held is the observation used to test rejection of corrupted traces.
	Held = save + "/after_parent"
)

// TLC encodes each edge as [[index, state], action, [index, state]].
// Keep the entire state to detect discontinuities even in fields we don't use.
type node struct {
	index int
	state map[string]any
}

type edge struct {
	from, to node
	action   struct {
		Name    string
		Context struct{ T string }
	}
}

func tuple(data []byte, fields ...any) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(data, &parts); err != nil {
		return err
	}
	if len(parts) != len(fields) {
		return fmt.Errorf("expected %d tuple fields, got %d", len(fields), len(parts))
	}
	for i, field := range fields {
		if err := json.Unmarshal(parts[i], field); err != nil {
			return err
		}
	}
	return nil
}

func (n *node) UnmarshalJSON(data []byte) error {
	return tuple(data, &n.index, &n.state)
}

func (e *edge) UnmarshalJSON(data []byte) error {
	return tuple(data, &e.from, &e.action, &e.to)
}

// Schedule validates a linear TLC trace and returns its actions and initial state.
func Schedule(data []byte) (string, map[string]any, error) {
	var dump struct{ Counterexample struct{ Action []edge } }
	if err := json.Unmarshal(data, &dump); err != nil {
		return "", nil, err
	}
	edges := dump.Counterexample.Action
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Compare(a.from.index, b.from.index) })
	actions := make([]string, len(edges))
	for i, e := range edges {
		if e.from.index != i+1 || e.to.index != i+2 || e.from.state == nil || e.to.state == nil ||
			(i > 0 && !reflect.DeepEqual(edges[i-1].to.state, e.from.state)) {
			return "", nil, fmt.Errorf("nonlinear counterexample at step %d", i+1)
		}
		actions[i] = e.action.Name
		// TLC reports the parameterized action, not its wrapper. A
		// Write(shared) and Write(local) interrupt different Git reads.
		if tier := e.action.Context.T; tier != "" {
			actions[i] += "(" + tier + ")"
		}
	}
	if len(edges) == 0 {
		return "", nil, errors.New("empty counterexample")
	}
	steps := strings.Join(actions, " -> ")
	fmt.Println(steps)
	return steps, edges[0].from.state, nil
}

// Fixture accepts only schedules the Git fixtures can interrupt at the same point.
func Fixture(data []byte) (string, error) {
	steps, initial, err := Schedule(data)
	if err != nil {
		return "", err
	}
	switch steps {
	case "CommitC -> Preflight -> Inspect -> PublishA -> Recheck -> PublishB -> Checkout -> PublishC":
		return blobs + "/late_commit", nil
	case "Preflight -> Inspect -> EditMetadataA -> PublishA":
		return blobs + "/metadata_moved", nil
	case "EditMetadataA -> Preflight -> Inspect -> PublishA":
		return blobs + "/late_metadata", nil
	case "Preflight -> Inspect -> PublishA -> SaveB -> Recheck -> PublishB":
		return Held, nil
	case "Preflight -> Inspect -> SaveB -> PublishA -> Recheck -> PublishB":
		return save + "/after_inspection", nil
	case "Preflight -> Inspect -> PublishA -> Recheck -> PublishB -> SaveB -> Checkout":
		conflict, ok := initial["conflict"].(bool)
		if !ok {
			return "", errors.New("missing conflict flag in initial state")
		}
		if conflict {
			return save + "/incoming_tracked", nil
		}
		return save + "/after_publication", nil
	default:
		return "", fmt.Errorf("cannot reproduce this schedule in Go: %s", steps)
	}
}

// Trace is one observed worktree schedule. Missing observations must be
// distinguishable from a reported false value.
type Trace struct {
	Scenario string   `json:"scenario,omitempty"`
	Events   []string `json:"events"`
	Conflict *bool    `json:"conflict,omitempty"`
	Draft    *bool    `json:"draft,omitempty"`
	Held     *bool    `json:"held,omitempty"`
	Failed   *bool    `json:"failed,omitempty"`
	B        *bool    `json:"b,omitempty"`
	C        *bool    `json:"c,omitempty"`
}

// Observations reads go test -json. A successful exit alone doesn't prove
// the selected subtests ran, since renamed or skipped cases can also pass.
func Observations(data []byte, required []string) (map[string]Trace, error) {
	passed := map[string]bool{}
	saves := map[string]bool{}
	traces := map[string]Trace{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var event struct{ Test, Action, Output string }
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if event.Action == "pass" {
			passed[event.Test] = true
		}
		if !strings.HasPrefix(event.Test, save+"/") {
			if _, value, ok := strings.Cut(event.Output, "worktree-event "); ok {
				t := traces[event.Test]
				t.Events = append(t.Events, strings.TrimSpace(value))
				traces[event.Test] = t
			}
			continue
		}
		saves[event.Test] = true
		if _, row, ok := strings.Cut(event.Output, "restack-trace "); ok {
			var t Trace
			if err := json.Unmarshal([]byte(row), &t); err != nil {
				return nil, fmt.Errorf("%s: %w", event.Test, err)
			}
			if t.Events == nil || t.Conflict == nil || t.Draft == nil || t.Held == nil || t.Failed == nil || t.B == nil || t.C == nil {
				return nil, fmt.Errorf("%s: incomplete trace", event.Test)
			}
			if _, exists := traces[event.Test]; exists {
				return nil, fmt.Errorf("%s: duplicate trace", event.Test)
			}
			traces[event.Test] = t
		}
	}
	for _, name := range required {
		if !passed[name] {
			return nil, fmt.Errorf("missing pass for %s", name)
		}
	}
	for name := range saves {
		if _, ok := traces[name]; !ok || !passed[name] {
			return nil, fmt.Errorf("missing trace or pass for %s", name)
		}
	}
	return traces, nil
}

// Run exercises the selected fixture families and requires the exact
// subtests matched by TLC.
func Run(pkg string, cases []string) (map[string]Trace, error) {
	slices.Sort(cases)
	cases = slices.Compact(cases)
	fmt.Println("Checking " + strings.Join(cases, ", "))
	names := make([]string, 0, len(cases))
	for _, test := range cases {
		name, _, _ := strings.Cut(test, "/")
		names = append(names, regexp.QuoteMeta(name))
	}
	cmd := exec.Command("go", "test", "-count=1", "-json", pkg, "-run", "^("+strings.Join(slices.Compact(names), "|")+")$")
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("replay %s: %w\n%s", pkg, err, output)
	}
	return Observations(output, cases)
}
