package fleetv1

import "encoding/json"

// Server and Profile are the full views; Precondition is present only when the
// caller may edit.
type Server struct {
	Environment  Env             `json:"environment"`
	Team         string          `json:"team"`
	Name         string          `json:"name"`
	Spec         json.RawMessage `json:"spec"`
	Status       json.RawMessage `json:"status"`
	Precondition string          `json:"precondition,omitempty"`
}

type Profile = Server

// GrantExcerpt is what a server owner sees of a profile: no spec, other
// grants, actors or edit precondition.
type GrantExcerpt struct {
	Environment Env        `json:"environment"`
	Team        string     `json:"team"`
	Name        string     `json:"name"`
	Grant       GrantState `json:"grant"`
}

type GrantState struct {
	ServerRef string `json:"serverRef"`
	State     string `json:"state"`
}
