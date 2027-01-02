package split_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/split"
	"github.com/getstackit/stackit/internal/app/actiondeps"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/testhelpers"
	"github.com/getstackit/stackit/testhelpers/scenario"
)

type interruptSplit struct {
	split.Engine
	afterApply func()
}

func (e interruptSplit) RestoreSplit(ctx context.Context, saved git.SplitSelection) error {
	if err := e.Engine.RestoreSplit(ctx, saved); err != nil {
		return err
	}
	e.afterApply()
	return nil
}

func (e interruptSplit) Commit(ctx context.Context, options git.CommitOptions) error {
	if options.Message == "extracted" {
		return errors.New("interrupted commit")
	}
	return e.Engine.Commit(ctx, options)
}

func TestSplitInterrupted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		direction split.Direction
		peer      bool
	}{
		{"child", split.DirectionAbove, false}, {"parent", split.DirectionBelow, false}, {"peer", split.DirectionBelow, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := scenario.NewScenario(t, testhelpers.BasicSceneSetup)
			s.CreateBranch("topic").CommitChange("keep", "keep").CommitChange("pick", "pick").TrackBranch("topic", "main").Rebuild()
			run := func(args ...string) string {
				t.Helper()
				out, err := s.Git.Run(ctx, args...)
				require.NoError(t, err)
				return out
			}
			original := run("rev-parse", "topic")
			expected := run("show", "topic:pick_test.txt")
			peer := ""
			eng := interruptSplit{s.Context.Engine, func() {
				ref := run("for-each-ref", "--format=%(refname)", "refs/stackit/split/")
				require.NotEmpty(t, ref)
				require.Equal(t, expected, run("show", ref+":pick_test.txt"))
				if tc.peer {
					peer = run("commit-tree", "topic^{tree}", "-p", "topic", "-m", "peer")
					run("update-ref", "refs/heads/topic", peer)
				}
			}}
			err := split.Action(ctx, split.Deps{Engine: eng, MutationDeps: actiondeps.Mutation(s.Context), Prompts: s.Context.Prompts()}, split.Options{Style: split.StyleFile, Direction: tc.direction, Pathspecs: []string{"pick_test.txt"}, Name: "selected", Message: "extracted"}, nil)
			require.ErrorContains(t, err, "interrupted commit")
			switch {
			case tc.peer:
				require.NotEmpty(t, peer)
				require.Equal(t, peer, run("rev-parse", "topic"))
			case tc.direction == split.DirectionBelow:
				require.Equal(t, original, run("rev-parse", "topic"))
			default:
				require.Equal(t, "selected", run("branch", "--show-current"))
				require.Equal(t, expected, run("show", ":pick_test.txt"))
			}
		})
	}
}
