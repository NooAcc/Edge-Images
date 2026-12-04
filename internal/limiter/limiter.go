// Package limiter provides a counting semaphore used to bound the amount of
// concurrent heavy work (downloads, image decoding) across handlers.
package limiter

import (
	"context"

	"edge-image/internal/config"
)

// Limiter is a counting semaphore. Share one instance between every component
// that must count against the same limit.
type Limiter struct {
	slots chan struct{}
}

// New returns a Limiter allowing n concurrent holders. n < 1 falls back to
// config.DefaultBatchConcurrency.
func New(n int) *Limiter {
	if n < 1 {
		n = config.DefaultBatchConcurrency
	}
	return &Limiter{slots: make(chan struct{}, n)}
}

// Acquire reserves a slot, returning false if ctx ends first. Every
// successful Acquire must be paired with exactly one Release.
func (l *Limiter) Acquire(ctx context.Context) bool {
	select {
	case l.slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// Release frees a slot obtained from Acquire.
func (l *Limiter) Release() { <-l.slots }

// Cap reports the maximum number of concurrent holders.
func (l *Limiter) Cap() int { return cap(l.slots) }
