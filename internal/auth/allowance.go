package auth

import (
	"sync"
	"time"
)

type allowance struct {
	mu     sync.Mutex
	now    func() time.Time
	window time.Duration
	taken  []time.Time
	next   int
}

func newAllowance(limit int, window time.Duration, now func() time.Time) *allowance {
	return &allowance{now: now, window: window, taken: make([]time.Time, limit)}
}

func (a *allowance) take() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	oldest := a.taken[a.next]
	if wait := oldest.Add(a.window).Sub(now); !oldest.IsZero() && wait > 0 {
		return &RateLimited{Wait: wait}
	}
	a.taken[a.next] = now
	a.next = (a.next + 1) % len(a.taken)
	return nil
}
