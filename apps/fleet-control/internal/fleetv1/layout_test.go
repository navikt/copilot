package fleetv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"sync"
)

// store is the reference controller semantics, used under both layouts.
type rec struct {
	spec         string
	rev          int
	pending      int // generation awaiting approval, 0 none
	live         int
	revoked      bool
	grants       map[string]bool
	approvedGens map[int]bool
	specs        map[int]string
}

type key struct {
	env              Env
	kind, team, name string
}

type store struct {
	mu sync.Mutex
	m  map[key]*rec
}

func newStore() *store { return &store{m: map[key]*rec{}} }

func dig(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:8]) }

func (r *rec) res(k key) Resource {
	g := r.pending
	if g == 0 {
		g = r.live
	}
	sp := r.specs[g]
	live := ""
	if r.live > 0 && !r.revoked {
		live = strconv.Itoa(r.live)
	}
	return Resource{Env: k.env, Kind: k.kind, Team: k.team, Name: k.name, Spec: r.spec, Rev: strconv.Itoa(r.rev), Gen: strconv.Itoa(g), Digest: dig(sp), Live: live}
}

func (s *store) get(k key) (Resource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[k]
	if !ok {
		return Resource{}, ReasonError("NotFound")
	}
	return r.res(k), nil
}

func (s *store) apply(env Env, m Mutation) (Resource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{env, m.Kind, m.Team, m.Name}
	if m.Op == "create" {
		if _, ok := s.m[k]; ok {
			return Resource{}, ReasonError("AlreadyExists")
		}
		r := &rec{spec: m.Spec, rev: 1, pending: 1, grants: map[string]bool{}, approvedGens: map[int]bool{}, specs: map[int]string{1: m.Spec}}
		s.m[k] = r
		return r.res(k), nil
	}
	r, ok := s.m[k]
	if !ok {
		return Resource{}, ReasonError("NotFound")
	}
	if strconv.Itoa(r.rev) != m.Rev {
		return Resource{}, ReasonError("StaleResourceVersion")
	}
	cur := r.res(k)
	switch m.Op {
	case "edit":
		g := len(r.specs) + 1
		r.specs[g], r.pending, r.spec = m.Spec, g, m.Spec
	case "approve":
		if r.pending == 0 || m.Gen != strconv.Itoa(r.pending) {
			return Resource{}, ReasonError("GenerationNotPending")
		}
		if m.Digest != cur.Digest {
			return Resource{}, ReasonError("ContentHashMismatch")
		}
		if r.revoked {
			return Resource{}, ReasonError("ServerRevoked")
		}
		r.live, r.approvedGens[r.pending], r.pending = r.pending, true, 0
	case "revoke":
		if r.live == 0 || m.Gen != strconv.Itoa(r.live) {
			return Resource{}, ReasonError("GenerationNotPending")
		}
		r.revoked = true
	case "rollback":
		to, _ := strconv.Atoi(m.Gen)
		if m.FromGen != strconv.Itoa(r.live) {
			return Resource{}, ReasonError("FromGenerationMismatch")
		}
		if r.revoked {
			return Resource{}, ReasonError("RollbackRevoked")
		}
		if !r.approvedGens[to] {
			return Resource{}, ReasonError("RollbackTargetNotApproved")
		}
		r.live = to
	case "grant", "ungrant":
		srv := s.m[key{env, "mcpserver", m.Team, m.ServerRef}]
		if srv != nil && srv.revoked {
			return Resource{}, ReasonError("ServerRevoked")
		}
		if srv == nil || srv.live == 0 {
			return Resource{}, ReasonError("NotPublished")
		}
		if m.Op == "grant" {
			if r.grants[m.ServerRef] {
				return Resource{}, ReasonError("AlreadyGranted")
			}
			r.grants[m.ServerRef] = true
		} else {
			if !r.grants[m.ServerRef] {
				return Resource{}, ReasonError("NoActiveGrant")
			}
			delete(r.grants, m.ServerRef)
		}
	default:
		return Resource{}, ReasonError("BadRequest")
	}
	r.rev++
	return r.res(k), nil
}

// layout A: one store (and so one lock domain) per environment.
type splitLayout struct{ dev, prod *store }

func (l splitLayout) backend(env Env) Backend {
	if env == Dev {
		return view{l.dev, env}
	}
	return view{l.prod, env}
}

// layout B: one store keyed by environment.
type unifiedLayout struct{ s *store }

func (l unifiedLayout) backend(env Env) Backend { return view{l.s, env} }

type view struct {
	s   *store
	env Env
}

func (v view) Get(_ context.Context, kind, team, name string) (Resource, error) {
	return v.s.get(key{v.env, kind, team, name})
}
func (v view) Apply(_ context.Context, m Mutation) (Resource, error) { return v.s.apply(v.env, m) }
