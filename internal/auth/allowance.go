package auth

import (
	"sync"
	"time"
)

type allowance struct {
	mu     sync.Mutex
	window time.Duration
	taken  []time.Time
	next   int
}

func newAllowance(limit int, window time.Duration) *allowance {
	return &allowance{window: window, taken: make([]time.Time, limit)}
}

func (a *allowance) take(now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	oldest := a.taken[a.next]
	if wait := oldest.Add(a.window).Sub(now); !oldest.IsZero() && wait > 0 {
		return wait
	}
	a.taken[a.next] = now
	a.next = (a.next + 1) % len(a.taken)
	return 0
}
