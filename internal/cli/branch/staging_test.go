package branch

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStagingChoices(t *testing.T) {
	t.Parallel()
	choices := stagingOptions(2, 3, true)
	require.Equal(t, "Stage all 5 files", choices[0].Label)
	require.Equal(t, "tracked", choices[1].Value)
	require.Equal(t, "patch", choices[2].Value)
	require.Equal(t, "empty", choices[3].Value)
	require.Equal(t, "cancel", choices[4].Value)
	choices = stagingOptions(0, 1, false)
	require.Len(t, choices, 2)
	require.Equal(t, "stage-all", choices[0].Value)
	require.Equal(t, "cancel", choices[1].Value)
}
