package api

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
)

// wantStopped checks job id as the API renders it: the true condition typ with reason cause and
// message, and stoppedBy of kind; an ident or oid in stoppedBy fails (#3757).
func wantStopped(t *testing.T, db *DB, id int64, typ, cause, kind, message string) {
	t.Helper()
	ctx := context.Background()
	var team string
	if err := db.pool.QueryRow(ctx, `SELECT team FROM runtime_jobs WHERE id = $1`, id).Scan(&team); err != nil {
		t.Fatal(err)
	}
	_, j, err := scanJob(db.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), team)
	if err != nil {
		t.Fatal(err)
	}
	c := condOfV1(j.Status.Conditions, typ)
	if c.Status != "True" || c.Reason != cause || c.Message != message {
		t.Errorf("job %d %s: %+v, want reason %s message %q", id, typ, c, cause, message)
	}
	for _, o := range j.Status.Conditions {
		// Cancelled and Killed are also the state names every condition carries.
		if o.Status != "True" && o.Reason == cause && cause != stopCancelled && cause != stopKilled {
			t.Errorf("job %d: false condition %s carries the cause", id, o.Type)
		}
	}
	by := j.Status.StoppedBy
	if by == nil || by.Kind != kind {
		t.Fatalf("job %d stoppedBy %+v, want kind %s", id, by, kind)
	}
	if kind != "System" && by.Team != team {
		t.Errorf("job %d stoppedBy team %q, want %q", id, by.Team, team)
	}
	noIdentInActor(t, by)
}

// identLike is a NAVident, or the oid prefix the test tokens carry (clientID is an app's id, not an oid).
func mustJob(t *testing.T, db *DB, id int64) AgentJob {
	t.Helper()
	_, j, err := scanJob(db.pool.QueryRow(context.Background(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), "team-a")
	if err != nil {
		t.Fatal(err)
	}
	return j
}

var identLike = regexp.MustCompile(`[A-Z]\d{6}|00000000-0000-4000-8000-`)

// noIdentInActor fails when any field of a looks like a NAVident or a person's oid.
func noIdentInActor(t *testing.T, a *Actor) {
	t.Helper()
	b, _ := json.Marshal(a)
	var m map[string]string
	_ = json.Unmarshal(b, &m)
	for k, v := range m {
		if identLike.MatchString(v) {
			t.Errorf("stoppedBy.%s = %q looks like an ident or oid", k, v)
		}
	}
}

func TestNoIdentInActorCatches(t *testing.T) {
	for _, a := range []*Actor{{Kind: "User", Name: "A123456"}, {Kind: "User", DisplayName: "00000000-0000-4000-8000-000000000001"}} {
		ft := &testing.T{}
		noIdentInActor(ft, a)
		if !ft.Failed() {
			t.Errorf("%+v passed", a)
		}
	}
}
