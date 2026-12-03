package fleetv1

import (
	"context"
	"encoding/hex"
	"errors"
	"time"
)

// Resource is the public projection every backend returns; Rev stays inside
// handles and is never serialized to clients.
type Resource struct {
	Env              Env
	Kind, Team, Name string
	Spec             string
	Rev, Gen, Digest string
	Live             string // live generation, "" when unpublished
}

// Mutation carries the verified preconditions to the controller, which
// rechecks them atomically with the write.
type Mutation struct {
	Op, Kind, Team, Name, Spec string
	Rev, Gen, Digest, FromGen  string
	ServerRef                  string
}

// Backend is one environment's controller. A backend must reject a mutation
// whose preconditions no longer hold with a private reason (see MapReason).
type Backend interface {
	Get(ctx context.Context, kind, team, name string) (Resource, error)
	Apply(ctx context.Context, m Mutation) (Resource, error)
}

// ReasonError is how a backend reports a private refusal.
type ReasonError string

func (r ReasonError) Error() string { return string(r) }

// Service dispatches to the backend for a validated environment only.
type Service struct {
	Keys    *Keys
	Backend func(Env) Backend
	Now     func() time.Time
}

// validSub: tokens carry SubjectHash(oid), never the raw id.
func validSub(sub string) bool {
	if len(sub) != 64 {
		return false
	}
	_, err := hex.DecodeString(sub)
	return err == nil
}

func (s *Service) backend(env Env) (Backend, error) {
	if !env.valid() || s.Backend == nil {
		return nil, &PublicError{Status: 400, Code: "invalid_environment"}
	}
	if b := s.Backend(env); b != nil {
		return b, nil
	}
	return nil, unavailable
}

func publicErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *PublicError
	var re ReasonError
	if errors.As(err, &pe) {
		return pe
	}
	if errors.As(err, &re) {
		return MapReason(string(re))
	}
	return unavailable
}

// Handle reads the resource in env and issues a handle for op. Preconditions
// are copied from what the controller reported, never from the caller.
func (s *Service) Handle(ctx context.Context, sub string, env Env, kind, team, name, op, serverRef, fromGen, toGen string) (string, Resource, error) {
	b, err := s.backend(env)
	if err != nil {
		return "", Resource{}, err
	}
	if !validSub(sub) {
		return "", Resource{}, errScope
	}
	r, err := b.Get(ctx, kind, team, name)
	if err != nil {
		return "", Resource{}, publicErr(err)
	}
	gen, digest := r.Gen, r.Digest
	if toGen != "" { // rollback: the reviewed target, not the current generation
		gen, digest = toGen, ""
	}
	tok, err := s.Keys.IssueHandle(Claims{Kind: kind, Env: env, Team: team, Name: name, Op: op, Rev: r.Rev, Gen: gen, Digest: digest, FromGen: fromGen, ServerRef: serverRef, Sub: sub}, s.Now())
	if err != nil {
		return "", Resource{}, unavailable
	}
	return tok, r, nil
}

// Mutate verifies the handle against the request, then dispatches. The
// preconditions sent to the controller come from the handle.
func (s *Service) Mutate(ctx context.Context, sub string, env Env, w Want, handle, spec string) (Resource, error) {
	b, err := s.backend(env)
	if err != nil {
		return Resource{}, err
	}
	w.Env = env
	if !validSub(sub) {
		return Resource{}, errScope
	}
	c, err := s.Keys.VerifyHandle(handle, w, sub, s.Now())
	if err != nil {
		return Resource{}, err
	}
	r, err := b.Apply(ctx, Mutation{Op: w.Op, Kind: w.Kind, Team: w.Team, Name: w.Name, Spec: spec, Rev: c.Rev, Gen: c.Gen, Digest: c.Digest, FromGen: c.FromGen, ServerRef: c.ServerRef})
	if err != nil {
		return Resource{}, publicErr(err)
	}
	return r, nil
}

// Create has no handle: there is no revision yet.
func (s *Service) Create(ctx context.Context, env Env, kind, team, name, spec string) (Resource, error) {
	b, err := s.backend(env)
	if err != nil {
		return Resource{}, err
	}
	r, err := b.Apply(ctx, Mutation{Op: "create", Kind: kind, Team: team, Name: name, Spec: spec})
	return r, publicErr(err)
}
