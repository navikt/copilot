package fleetv1

import (
	"encoding/json"
	"log"
)

// State is one environment's read outcome.
type State string

// Read outcomes per environment.
const (
	OK          State = "ok"
	NotFound    State = "notFound"
	Forbidden   State = "forbidden"
	Unavailable State = "unavailable"
)

// Provisional page bounds, per environment.
const (
	DefaultLimit = 50 // provisional until the worst case is measured (see PR)
	MaxLimit     = 200
	MaxPageBytes = 1 << 20
)

// Item is one record, tagged with the environment it came from.
type Item struct {
	Environment Env             `json:"environment"`
	Data        json.RawMessage `json:"data"`
}

// ErrBody is the public error code inside a result or envelope.
type ErrBody struct {
	Code string `json:"code"`
}

// Result is the outcome for one environment.
type Result struct {
	Environment Env      `json:"environment"`
	State       State    `json:"state"`
	NextCursor  string   `json:"nextCursor,omitempty"`
	Error       *ErrBody `json:"error,omitempty"`
}

// Envelope is the combined read response.
type Envelope struct {
	Items    []Item   `json:"items"`
	Results  []Result `json:"results"`
	Complete bool     `json:"complete"`
	Error    *ErrBody `json:"error,omitempty"`
}

// Answer is one environment's reply, tagged by the trusted dispatch target.
type Answer struct {
	Env   Env
	State State
	Items []Item
	Next  string
	Code  string // for Unavailable
}

// Merge builds the read envelope. An item that claims another environment than
// the one dispatched to is dropped and the environment becomes unavailable.
func Merge(answers []Answer) Envelope {
	e := Envelope{Items: []Item{}, Results: []Result{}, Complete: true}
	seen, dup, n := map[Env]bool{}, map[Env]bool{}, map[Env]int{}
	for _, a := range answers {
		if n[a.Env]++; n[a.Env] > 1 {
			dup[a.Env] = true
		}
	}
	for _, a := range answers {
		r := Result{Environment: a.Env, State: a.State}
		switch a.State {
		case OK, NotFound, Forbidden, Unavailable:
		default:
			r.State, a.Code = Unavailable, "dependency_unavailable"
		}
		if dup[a.Env] { // one answer per environment: a repeat is a caller bug, so no answer for it is trusted
			if seen[a.Env] {
				continue
			}
			r.State, a.Code = Unavailable, "dependency_unavailable"
		}
		seen[a.Env] = true
		if !a.Env.valid() {
			r.State, a.Code = Unavailable, "dependency_unavailable"
		}
		if r.State == OK {
			bad := false
			for _, it := range a.Items {
				if it.Environment != a.Env {
					bad = true
				}
			}
			if bad {
				r.State, a.Code = Unavailable, "dependency_unavailable"
			} else {
				e.Items = append(e.Items, a.Items...)
				r.NextCursor = a.Next
			}
		}
		if r.State == Unavailable {
			if a.Code == "" {
				a.Code = "dependency_unavailable"
			}
			r.Error = &ErrBody{Code: a.Code}
		}
		if r.State == Unavailable || r.NextCursor != "" {
			e.Complete = false
		}
		e.Results = append(e.Results, r)
	}
	return e
}

func (e Envelope) count(s State) int {
	n := 0
	for _, r := range e.Results {
		if r.State == s {
			n++
		}
	}
	return n
}

// ListStatus gives 200 unless no environment answered ok and one was unavailable
// (or there were no answers at all). notFound/forbidden-only lists are 200
// with no items.
func (e Envelope) ListStatus() int {
	if len(e.Results) == 0 || e.count(OK) == 0 && e.count(Unavailable) > 0 {
		return 503
	}
	return 200
}

// DetailStatus lets ok win, then unavailable (503, never 200 or 404), then 404
// if any environment said notFound, else 403.
func (e Envelope) DetailStatus() int {
	switch {
	case len(e.Results) == 0 || e.count(Unavailable) > 0 && e.count(OK) == 0:
		return 503
	case e.count(OK) > 0:
		return 200
	case e.count(NotFound) > 0:
		return 404
	}
	return 403
}

// WithError adds the top-level error on an aggregate failure.
func (e Envelope) WithError() Envelope {
	if s := e.DetailStatus(); s == 503 {
		e.Error = &ErrBody{Code: "dependency_unavailable"}
	} else if s == 404 {
		e.Error = &ErrBody{Code: "not_found"}
	} else if s == 403 {
		e.Error = &ErrBody{Code: "forbidden"}
	}
	return e
}

// ClampLimit applies the default and the maximum.
func ClampLimit(n int) int {
	if n <= 0 {
		return DefaultLimit
	}
	return min(n, MaxLimit)
}

// TooLarge turns CutPage's oversize result into the environment's answer.
func TooLarge(env Env, kind, name string) Answer {
	log.Printf("fleetv1: item over page cap: env=%s kind=%s name=%s", env, kind, name)
	return Answer{Env: env, State: Unavailable, Code: "item_too_large"}
}

var errTooLarge = &ErrBody{Code: "item_too_large"}

// CutPage returns the longest prefix within limit and maxBytes. more means a
// nextCursor is required; a first item over maxBytes is item_too_large.
func CutPage(items []Item, limit, maxBytes int) (page []Item, more bool, bad *ErrBody) {
	limit, n := ClampLimit(limit), 0
	for i, it := range items {
		n += len(it.Data)
		if n > maxBytes {
			if i == 0 {
				return nil, false, errTooLarge
			}
			return items[:i], true, nil
		}
		if i == limit {
			return items[:i], true, nil
		}
	}
	return items, false, nil
}
