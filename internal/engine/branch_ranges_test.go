package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestBranchRanges(t *testing.T) {
	t.Parallel()
	s := DisplaySnapshot{
		StackSnapshot: NewStackSnapshot("main", "fallback", []BranchSnapshot{
			{Name: "main"},
			{Name: "fallback", Parent: "main"},
			{Name: "stored", Parent: "gone", ParentBranchRevision: "old"},
			{Name: "orphan", Parent: "gone"},
			{Name: "empty", Parent: "main"},
			{Name: "missing", Parent: "main"},
		}, SortStrategyAlphabetical),
		revisions: RevisionMap{"main": "base", "fallback": "f", "stored": "s", "orphan": "o", "empty": "base"},
	}
	names := []string{"stored", "orphan", "empty", "missing", "fallback", "main"}
	ranges := s.BranchRanges(names)
	names[0] = "changed"
	ranges.Heads()[0] = "changed"
	ranges.HistoryRanges()[0].Base = "changed"

	require.Equal(t, []string{"s", "o", "base", "f", "base"}, ranges.Heads())
	require.Equal(t, []git.RevRange{
		{Base: "old", Head: "s"},
		{Base: "base", Head: "base"},
		{Base: "base", Head: "f"},
	}, ranges.HistoryRanges())
	var changed []string
	for name := range ranges.changed() {
		changed = append(changed, name)
	}
	require.Equal(t, []string{"stored", "fallback"}, changed)
	for _, name := range []string{"missing", "unknown"} {
		_, err := ranges.Get(name)
		require.Error(t, err)
	}
}
