package replay

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFixture(t *testing.T) {
	t.Parallel()
	const steps = "Preflight Inspect PublishA Recheck PublishB SaveB Checkout"
	for _, tc := range []struct {
		steps    string
		conflict bool
		want     string
	}{
		{"CommitC Preflight Inspect PublishA Recheck PublishB Checkout PublishC", false, blobs + "/late_commit"},
		{"Preflight Inspect EditMetadataA PublishA", false, blobs + "/metadata_moved"},
		{"EditMetadataA Preflight Inspect PublishA", false, blobs + "/late_metadata"},
		{"Preflight Inspect PublishA SaveB Recheck PublishB", false, Held},
		{"Preflight Inspect SaveB PublishA Recheck PublishB", false, save + "/after_inspection"},
		{steps, false, save + "/after_publication"},
		{steps, true, save + "/incoming_tracked"},
		{"Preflight Inspect PublishA Recheck SaveB PublishB Checkout", false, ""},
	} {
		actions := strings.Fields(tc.steps)
		edges := make([]any, 0, len(actions))
		state := map[string]bool{"conflict": tc.conflict}
		for i, step := range actions {
			edges = append(edges, []any{[]any{i + 1, state}, map[string]string{"name": step}, []any{i + 2, state}})
		}
		// TLC's action graph need not arrive in execution order.
		edges[0], edges[1] = edges[1], edges[0]
		data, err := json.Marshal(map[string]any{"counterexample": map[string]any{"action": edges}})
		require.NoError(t, err)
		got, err := Fixture(data)
		if tc.want == "" {
			require.ErrorContains(t, err, "cannot reproduce")
		} else {
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		}
	}
}

func TestRejectBrokenEdge(t *testing.T) {
	t.Parallel()
	for _, edge := range []string{
		`[[2,{}],{"name":"Inspect"}]`,
		`[[2,{}],{"name":"Inspect"},[4,{}]]`,
		`[[2,{"dirty":true}],{"name":"Inspect"},[3,{}]]`,
	} {
		_, err := Fixture(fmt.Appendf(nil, `{"counterexample":{"action":[[[1,{}],{"name":"Preflight"},[2,{}]],%s]}}`, edge))
		require.Error(t, err)
		require.NotContains(t, err.Error(), "cannot reproduce")
	}
}

func TestObservations(t *testing.T) {
	t.Parallel()
	const trace = `restack-trace {"events":["a","save"],"conflict":false,"draft":true,"held":true,"failed":false,"b":false,"c":false}`
	event := func(test, action, output string) string {
		data, err := json.Marshal(map[string]string{"Test": test, "Action": action, "Output": output})
		require.NoError(t, err)
		return string(data) + "\n"
	}
	pass := event(Held, "pass", "")
	row := event(Held, "output", trace)
	got, err := Observations([]byte(row+pass), []string{Held})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "save"}, got[Held].Events)
	require.True(t, *got[Held].Draft)
	for _, invalid := range []string{
		pass, row, row + row + pass, row + event(Held, "skip", ""), row + pass + event(save+"/another", "pass", ""),
		event(Held, "output", "restack-trace {}") + pass,
	} {
		_, err := Observations([]byte(invalid), []string{Held})
		require.Error(t, err)
	}
	_, err = Observations([]byte(row+pass), []string{blobs + "/renamed"})
	require.ErrorContains(t, err, "renamed")
}

func TestWorktreeEventOrder(t *testing.T) {
	t.Parallel()
	rows, err := Observations([]byte(`{"Test":"a","Action":"output","Output":"file.go:3: worktree-event first\n"}
{"Test":"b","Action":"output","Output":"worktree-event other"}
{"Test":"a","Action":"output","Output":"worktree-event second"}
{"Test":"a","Action":"pass"}
{"Test":"b","Action":"pass"}`), []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, []string{"first", "second"}, rows["a"].Events)
	require.Equal(t, []string{"other"}, rows["b"].Events)
}
