package timeutil

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBackoff(t *testing.T) {
	t.Parallel()

	b := NewBackoff(time.Second, 10*time.Second)
	for _, seconds := range []time.Duration{1, 2, 4, 8, 10, 10} {
		require.Equal(t, seconds*time.Second, b.Next())
	}

	b = NewBackoff(time.Minute, time.Second)
	require.Equal(t, time.Second, b.Next())

	b = NewBackoff(1<<62, math.MaxInt64)
	require.Equal(t, time.Duration(1<<62), b.Next())
	require.Equal(t, time.Duration(math.MaxInt64), b.Next())
}

func TestBackoffWithJitter(t *testing.T) {
	t.Parallel()

	tiny := NewBackoff(time.Nanosecond, time.Second)
	require.Equal(t, time.Nanosecond, tiny.NextWithJitter())

	large := NewBackoff(math.MaxInt64, math.MaxInt64)
	require.Positive(t, large.NextWithJitter())

	b := NewBackoff(100*time.Millisecond, 1600*time.Millisecond)
	for _, ms := range []time.Duration{100, 200, 400, 800, 1600, 1600} {
		base := ms * time.Millisecond
		delay := b.NextWithJitter()
		require.GreaterOrEqual(t, delay, base-base/4)
		require.Less(t, delay, base+base/4)
	}
}
