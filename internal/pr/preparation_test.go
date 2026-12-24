package pr

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreparationTrailer(t *testing.T) {
	p := Preparation{1, "github.com/org/repo", Revision{"main", strings.Repeat("a", 40)}, []Member{
		{Revision{"one", strings.Repeat("b", 40)}, 1, "main"},
		{Revision{"two", strings.Repeat("c", 40)}, 2, "one"},
	}}
	line := p.Trailer()
	got, err := ParsePreparation("Subject\n\n" + line + "\n")
	require.NoError(t, err)
	require.Equal(t, p, got)
	for _, invalid := range []string{line + "\n" + line, strings.Replace(line, `"version":1`, `"version":2`, 1), strings.Replace(line, `"pr":2`, `"pr":1`, 1), strings.Replace(line, `"base":"one"`, `"base":"main"`, 1), strings.Replace(line, `"pr":2`, `"pr":1,"pr":2`, 1)} {
		_, err = ParsePreparation(invalid)
		require.Error(t, err)
	}
	name := p.UtilityBranch()
	p.Base.SHA = strings.Repeat("d", 40)
	require.Equal(t, name, p.UtilityBranch())
	p.Members[0].SHA = p.Base.SHA
	require.NotEqual(t, name, p.UtilityBranch())
}
