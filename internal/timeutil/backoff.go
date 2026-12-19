package timeutil

import (
	"math"
	"math/rand/v2"
	"time"
)

// Backoff tracks the delay for one retry loop. Create a new one per operation.
type Backoff struct {
	delay time.Duration
	limit time.Duration
}

// NewBackoff starts at initial and doubles the base delay up to limit.
// Both durations must be positive.
func NewBackoff(initial, limit time.Duration) Backoff {
	if initial <= 0 || limit <= 0 {
		panic("backoff durations must be positive")
	}
	return Backoff{delay: min(initial, limit), limit: limit}
}

// Next returns the current delay and advances the backoff.
func (b *Backoff) Next() time.Duration {
	delay := b.delay
	// Limit the increment before adding to avoid overflowing time.Duration.
	b.delay += min(delay, b.limit-delay)
	return delay
}

// NextWithJitter adds up to ±25% jitter to Next's capped base delay.
// Jitter does not affect the following delay.
func (b *Backoff) NextWithJitter() time.Duration {
	delay := b.Next()
	spread := delay / 4
	if spread == 0 {
		return delay
	}
	// Randomness only spreads out concurrent retries.
	upper := min(spread, math.MaxInt64-delay)
	return delay - spread + rand.N(spread+upper) //nolint:gosec
}
