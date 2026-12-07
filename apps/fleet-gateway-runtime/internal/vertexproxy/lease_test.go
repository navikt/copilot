package vertexproxy

import (
	"context"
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

// Holder, queued waiter, revoke, then a third arrival: lookups never overlap, each sees the one before it,
// a revoke does not drop the lock under its waiters, and the lock entry goes once the last user leaves.
func TestLockSerializesAcrossRevoke(t *testing.T) {
	var s Leases
	const key = "p\x00j"
	end := time.Now().Add(time.Minute)
	unlock, err := s.Lock(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	old := s.Publish(key, "lease-1", "copilot", end)

	order := make(chan string, 2)
	run := func(name string) {
		u, err := s.Lock(context.Background(), key)
		if err != nil {
			t.Error(err)
			return
		}
		order <- name
		s.Publish(key, "lease-1", "copilot", end)
		u()
	}
	go run("waiter")
	waitUsers(t, &s, key, 2)
	s.Revoke(key)
	go run("third")
	waitUsers(t, &s, key, 3)
	select {
	case n := <-order:
		t.Fatalf("%s ran while the lock was held", n)
	default:
	}
	unlock()
	<-order
	<-order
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
