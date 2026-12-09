package vertexproxy

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func (s *Leases) users(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if jl := s.locks[key]; jl != nil {
		return jl.users
	}
	return 0
}

func waitUsers(t *testing.T, s *Leases, key string, n int) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); s.users(key) != n; {
		if time.Now().After(deadline) {
			t.Fatalf("users = %d, want %d", s.users(key), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func (s *Leases) current(key string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.gens[key]; g != nil {
		return g.end, true
	}
	return time.Time{}, false
}

// Holder, queued waiter, revoke, then a third arrival: lookups never overlap, each sees the publication of the
// one before it, a revoke does not drop the lock under its waiters, and the lock entry goes with its last user.
func TestLockSerializesAcrossRevoke(t *testing.T) {
	var s Leases
	const key = "p\x00j"
	base := time.Now().Add(time.Minute)
	unlock, err := s.Lock(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	old := s.Publish(key, "lease-1", "copilot", base)

	type step struct {
		saw     time.Time
		sawLive bool
		wrote   time.Time
	}
	var active atomic.Int32
	var seq atomic.Int64
	steps := make(chan step, 2)
	run := func() {
		u, err := s.Lock(context.Background(), key)
		if err != nil {
			t.Error(err)
			return
		}
		if active.Add(1) != 1 {
			t.Error("two lookups held the lock at once")
		}
		saw, live := s.current(key)
		time.Sleep(5 * time.Millisecond) // a lookup takes time; an overlapping one would be caught above
		wrote := base.Add(time.Duration(seq.Add(1)) * time.Second)
		s.Publish(key, "lease-1", "copilot", wrote)
		steps <- step{saw, live, wrote}
		active.Add(-1)
		u()
	}
	go run()
	waitUsers(t, &s, key, 2)
	s.Revoke(key)
	go run()
	waitUsers(t, &s, key, 3)
	time.Sleep(20 * time.Millisecond)
	if n := len(steps); n != 0 {
		t.Fatalf("%d lookups ran while the lock was held", n)
	}
	unlock()
	first, second := <-steps, <-steps
	if first.sawLive {
		t.Errorf("first lookup saw %v, want the revoke", first.saw)
	}
	if !second.sawLive || !second.saw.Equal(first.wrote) {
		t.Errorf("second lookup saw %v (live %v), want the first one's %v", second.saw, second.sawLive, first.wrote)
	}
	waitUsers(t, &s, key, 0)
	if _, _, live := old.State(); live {
		t.Error("revoked generation came back")
	}

	// A waiter cancelled while queued leaves no lock behind.
	unlock, _ = s.Lock(context.Background(), key)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := s.Lock(ctx, key); done <- err }()
	waitUsers(t, &s, key, 2)
	cancel()
	if err := <-done; err == nil {
		t.Error("cancelled waiter got the lock")
	}
	unlock()
	waitUsers(t, &s, key, 0)
}
