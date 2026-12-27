package absorbreview

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/actions/absorb"
	"github.com/getstackit/stackit/internal/git"
)

func TestReview(t *testing.T) {
	t.Parallel()
	m := newAbsorbReview([]absorb.Proposal{
		{Hunk: git.Hunk{File: "policy", Content: "-old\n+fixed"}, Branch: "auth", SHA: "old"},
		{Hunk: git.Hunk{File: "policy.test", IsNewFile: true, Content: "+test"}}},
		[]absorb.Destination{{Branch: "ui", SHA: "current"}, {Branch: "auth", SHA: "tip"}})
	press := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	require.Equal(t, 1, m.cursor)
	require.Contains(t, m.View().Content, "Leave staged")
	press(tea.KeyLeft)
	require.Equal(t, "tip", m.rows[1].choices[m.rows[1].choice].SHA)
	press(tea.KeyUp)
	require.Contains(t, m.View().Content, "+fixed")
	press(tea.KeySpace)
	require.Zero(t, m.rows[0].choice)
	press(tea.KeySpace)
	require.Equal(t, "old", m.rows[0].choices[m.rows[0].choice].SHA)
	press(tea.KeyEsc)
	require.False(t, m.Done)
	press(tea.KeyEnter)
	require.True(t, m.Done)
}

func TestReviewDropsCarriageReturns(t *testing.T) {
	t.Parallel()
	m := newAbsorbReview([]absorb.Proposal{
		{Hunk: git.Hunk{File: "crlf", Content: "@@ -1 +1 @@\n-old\r\n+new\r\n"}},
	}, nil)
	require.Equal(t, []string{"@@ -1 +1 @@", "-old", "+new"}, m.rows[0].lines)
}
