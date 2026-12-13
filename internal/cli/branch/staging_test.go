package branch

import (
	"testing"
	"time"

	"github.com/getstackit/stackit/internal/errors"

	"github.com/stretchr/testify/require"
)

func TestStagingChoices(t *testing.T) {
	t.Parallel()
	choices := stagingOptions(2, 3, true)
	require.Equal(t, "Stage all 5 files", choices[0].Label)
	require.Equal(t, "tracked", choices[1].Value)
	require.Equal(t, "patch", choices[2].Value)
	require.Equal(t, "files", choices[3].Value)
	require.Equal(t, "empty", choices[4].Value)
	require.Equal(t, "cancel", choices[5].Value)
	choices = stagingOptions(0, 1, false)
	require.Len(t, choices, 2)
	require.Equal(t, "stage-all", choices[0].Value)
	require.Equal(t, "cancel", choices[1].Value)
}

func TestFilePickerPreservesPathsAndCancelsEmpty(t *testing.T) {
	t.Parallel()
	opts, err := chooseFiles("Amend api", []string{"file"}, []string{"*\n.txt"}, func(_ string, labels []string) ([]string, error) {
		require.NotContains(t, labels[1], "\n")
		return labels[1:], nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"*\n.txt"}, opts.Paths)
	_, err = chooseFiles("Amend api", []string{"file"}, nil, func(string, []string) ([]string, error) { return nil, nil })
	require.ErrorIs(t, err, errors.ErrCanceled)
}

func TestDelayedRestackNotice(t *testing.T) {
	t.Parallel()
	called := make(chan struct{})
	stop := delayedRestackNotice(time.Hour, func() { close(called) })
	stop()
	stop()
	select {
	case <-called:
		t.Fatal("short restack printed a notice")
	default:
	}
	stop = delayedRestackNotice(0, func() { close(called) })
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("missing progress")
	}
	stop()
}
