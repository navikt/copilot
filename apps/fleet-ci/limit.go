package main

import (
	"sync"
	"time"
)

// limiter is a fixed one-minute window per key, in memory, per replica.
// shortcut: N replicas allow N times the limit (contract §5), the core's
// per-binding counter in Postgres is authoritative.
type limiter struct {
	perMin  int
	maxKeys int
	now     func() time.Time

	mu     sync.Mutex
	window time.Time
	counts map[string]int
}

func newLimiter(perMin, maxKeys int, now func() time.Time) *limiter {
	return &limiter{perMin: perMin, maxKeys: maxKeys, now: now, counts: map[string]int{}}
}

// allow reports whether key may proceed, and if not, the seconds until the window resets.
// The map is cleared every window and capped at maxKeys; a new key past the cap
// is refused (fail closed) so memory stays bounded.
func (l *limiter) allow(key string) (bool, int) {
	ok, _, retry := l.allowSat(key)
	return ok, retry
}

// allowSat is allow that also reports whether the refusal came from the key cap.
func (l *limiter) allowSat(key string) (ok, saturated bool, retry int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	w := now.Truncate(time.Minute)
	if !w.Equal(l.window) {
		l.window = w
		clear(l.counts)
	}
	retry = int(w.Add(time.Minute).Sub(now).Seconds()) + 1
	n, seen := l.counts[key]
	if !seen && len(l.counts) >= l.maxKeys {
		return false, true, retry
	}
	if n >= l.perMin {
		return false, false, retry
	}
	l.counts[key] = n + 1
	return true, false, 0
}
