package vertexproxy

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Lease is one generation of a job's lease: one lease ID and team, with the last confirmed end. A Grant carries
// the generation it was admitted on. When the job's lease is replaced, revoked or runs out, that generation is
// dead for good, so a later answer can never revive a call admitted on it.
type Lease struct {
	owner   *Leases
	key     string
	id      string
	team    string
	end     time.Time     // from time.Now(), so comparisons use the monotonic clock
	changed chan struct{} // closed when end moves or the generation dies
}

// State gives the current end and a channel that closes on the next change, read in one critical section so no
// change between the two is missed. live is false once the generation is replaced, revoked or past its end.
func (l *Lease) State() (end time.Time, changed <-chan struct{}, live bool) {
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	return l.end, l.changed, l.owner.gens[l.key] == l && time.Now().Before(l.end)
}

// Answer table: what one fleet-control lease lookup does to the job's lease here (leaseAuthz.lookup, vertex.go).
// setEnd publishes the confirmed end (renew or shorten), endNow revokes, noPublish leaves every other call alone.
//
//	answer                                              effect     error
//	200 no-store, valid, ttl > 0, command=continue      setEnd     nil
//	  same lease ID and team: keep, renew or shorten the end
//	  other lease ID or team: new generation; calls on the old one end
//	  arrived after send time + ttl: end stored as is, so the lease ends  (error: late)
//	200 no-store, valid, ttl = 0                        endNow     ErrNoAccess
//	200 no-store, valid, command=cancel                 endNow     ErrNoAccess
//	401 no-store (profile unknown, revoked or blocked)  endNow     ErrUnknownProfile  (every job of the profile)
//	404 no-store (no live lease in the profile's scope) endNow     ErrNoAccess
//	401 or 404 without no-store (auth guard, mux)       noPublish  outage
//	403, 5xx, any other status                          noPublish  outage
//	timeout, transport or Texas error                   noPublish  outage
//	malformed body: bad JSON, other job, no team or     noPublish  outage
//	  lease ID, ttl missing, < 0 or > 3600, unknown command
//
// Only answers from the lookup handler itself carry no-store, so only they are verdicts.
//
// Leases is the only place a lease end is written. Every lookup for a profile runs under Lock and publishes its
// answer before Unlock, so publications for a profile and its jobs are ordered and each reflects the newest answer.
type Leases struct {
	mu    sync.Mutex
	gens  map[string]*Lease
	locks map[string]*jobLock
}

type jobLock struct {
	ch    chan struct{}
	users int
}

// Lock serializes lookups for one profile (any key). It never waits while holding mu, and returns ctx's error without
// holding the lock if ctx ends first, so no I/O starts on a cancelled call.
func (s *Leases) Lock(ctx context.Context, key string) (unlock func(), err error) {
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]*jobLock{}
	}
	jl := s.locks[key]
	if jl == nil {
		jl = &jobLock{ch: make(chan struct{}, 1)}
		s.locks[key] = jl
	}
	jl.users++
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		if jl.users--; jl.users == 0 {
			delete(s.locks, key)
		}
		s.mu.Unlock()
	}
	select {
	case jl.ch <- struct{}{}:
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
	unlock = func() { <-jl.ch; drop() }
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// Publish records a confirmed answer for the job. The caller holds the profile's Lock. The same lease ID and team keep
// the generation and move its end, earlier or later; anything else starts a new generation and kills the old.
// An end that has already passed is stored as is, which ends the generation.
func (s *Leases) Publish(key, leaseID, team string, end time.Time) *Lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gens == nil {
		s.gens = map[string]*Lease{}
	}
	now := time.Now()
	for k, g := range s.gens { // a generation past its end is dead already; dropping it changes no answer
		if k != key && !now.Before(g.end) {
			delete(s.gens, k)
		}
	}
	g := s.gens[key]
	if g != nil && g.id == leaseID && g.team == team && now.Before(g.end) {
		if !g.end.Equal(end) {
			g.end = end
			close(g.changed)
			g.changed = make(chan struct{})
		}
		return g
	}
	if g != nil {
		close(g.changed)
	}
	g = &Lease{owner: s, key: key, id: leaseID, team: team, end: end, changed: make(chan struct{})}
	s.gens[key] = g
	return g
}

// RevokePrefix ends every generation whose key starts with prefix: fleet-control's 401 says the profile itself
// is gone, so every job under it ends, not just the one looked up. A lookup for another job of that profile
// still in flight may publish after this; its answer can only start a new generation, never revive these.
func (s *Leases) RevokePrefix(prefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, g := range s.gens {
		if strings.HasPrefix(k, prefix) {
			close(g.changed)
			delete(s.gens, k)
		}
	}
}

// Revoke records an authoritative "no live lease" for the job. The caller holds the profile's Lock.
func (s *Leases) Revoke(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.gens[key]; g != nil {
		close(g.changed)
		delete(s.gens, key)
	}
}
