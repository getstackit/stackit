package engine_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type saveDuringRestack struct {
	*restackBlobRunner
	events       []string
	saveAfter    string
	afterPublish func()
}

func (g *saveDuringRestack) UpdateRefs(ctx context.Context, updates []git.RefUpdate, message string) error {
	if err := g.Runner.UpdateRefs(ctx, updates, message); err != nil {
		return err
	}
	for _, u := range updates {
		branch, ok := strings.CutPrefix(u.RefName, "refs/heads/")
		if !ok {
			continue
		}
		g.events = append(g.events, branch)
		if branch == g.saveAfter {
			g.afterPublish()
		}
	}
	return nil
}

func TestSaveDuringPreparedRestack(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"after inspection", "after parent", "after publication", "incoming tracked", "incoming untracked"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup).WithLinearStack3()
			s.Checkout("main").CommitChange("advance", "main advances")
			if when == "incoming tracked" {
				s.CommitChange("1", "change the shared file")
			}
			g := &saveDuringRestack{restackBlobRunner: &restackBlobRunner{Runner: git.NewRunnerWithPath(s.Scene.Dir, nil)}}
			wt := git.WorktreePath(filepath.Join(t.TempDir(), "linked"))
			require.NoError(t, g.AddWorktree(ctx, wt, "b", git.WorktreeAttached))
			eng, err := engine.NewEngine(ctx, engine.Options{RepoRoot: s.Scene.Dir, Trunk: "main", Git: g})
			require.NoError(t, err)
			branches := engine.BranchesFromNames(eng, []string{"a", "b", "c"})
			plan, err := eng.PlanRestack(ctx, branches)
			require.NoError(t, err)
			prepared, report, err := eng.PrepareRestack(ctx, plan, engine.ValidateRebasesOpts{})
			require.NoError(t, err)
			require.True(t, report.Success)
			refs := []string{"b", "c", git.MetadataRefName("b"), git.MetadataRefName("c")}
			before := g.ReadRevisions(ctx, refs...).Values()

			file := "1_test.txt"
			if when == "incoming untracked" {
				file = "advance_test.txt"
			}
			path := filepath.Join(wt.String(), file)
			const draft = "saved by editor\n"
			save := func() {
				require.NoError(t, os.WriteFile(path, []byte(draft), 0o600))
				g.events = append(g.events, "save")
			}
			if when == "after inspection" {
				g.onBatch = func() error { save(); return nil }
			} else {
				g.saveAfter = "b"
				if when == "after parent" {
					g.saveAfter = "a"
				}
				g.afterPublish = save
			}
			batch, err := eng.ApplyRestack(ctx, branches, prepared, engine.RestackOpts{})
			data, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			require.Equal(t, draft, string(data))
			after := g.ReadRevisions(ctx, refs...).Values()
			// formal/Replay.tla matches the observed order against the model.
			// Read back the refs and file independently of the runner's events.
			trace, marshalErr := json.Marshal(map[string]any{
				"events": g.events, "conflict": when == "incoming tracked" || when == "incoming untracked",
				"draft": string(data) == draft, "held": batch.Results["b"].HeldBy != "", "failed": err != nil,
				"b": after["b"] != before["b"], "c": after["c"] != before["c"],
			})
			require.NoError(t, marshalErr)
			t.Logf("restack-trace %s", trace)
			switch when {
			case "after inspection", "after parent":
				require.NoError(t, err)
				require.Equal(t, report.NewSHAs["a"], batch.Results["a"].NewRev)
				require.Contains(t, batch.Results["b"].HeldBy, wt.String())
				require.Contains(t, batch.Results["c"].HeldBy, "ancestor b")
				require.Equal(t, before, after)
			case "after publication":
				require.NoError(t, err)
				require.FileExists(t, filepath.Join(wt.String(), "advance_test.txt"))
				require.Equal(t, report.NewSHAs["c"], after["c"])
			default:
				require.ErrorContains(t, err, wt.String())
				require.Equal(t, report.NewSHAs["b"], after["b"])
				require.NotEqual(t, before[refs[2]], after[refs[2]])
				require.Equal(t, before["c"], after["c"])
			}
		})
	}
}
