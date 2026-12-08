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
	ft := &testing.T{}
	noIdentInActor(ft, &Actor{Kind: "User", Name: "A123456"})
	noIdentInActor(ft, &Actor{Kind: "User", DisplayName: "00000000-0000-4000-8000-000000000001"})
	if !ft.Failed() {
		t.Fatal("an ident in stoppedBy passed")
	}
}

// A kill outranks an earlier cancel: the job ends killed, and the condition says Killed.
func TestRealPostgresKillOutranksCancel(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	_, l := e.claim(tok(1))
	if err := e.db.SetJobCommand(context.Background(), caller{Ident: "A111111"}, "team-a", id, cmdCancel, "first"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetJobCommand(context.Background(), caller{Ident: "A222222"}, "team-a", id, cmdKill, "second"); err != nil {
		t.Fatal(err)
	}
	e.heartbeat(l.LeaseID)
	wantStopped(t, e.db, id, "Killed", stopKilled, "User", "second")
}

// A job stopped before the stop was recorded keeps the state name and has no stoppedBy: nothing is guessed.
func TestRealPostgresOldStopRowShowsWhatIsKnown(t *testing.T) {
	e := newJobEnv(t)
	id := e.createJob(`{"kind":"review"}`)
	e.exec(`UPDATE runtime_jobs SET state = 'killed', command = 'kill', stop = NULL WHERE id = $1`, id)
	_, j, err := scanJob(e.db.pool.QueryRow(context.Background(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if c := condOfV1(j.Status.Conditions, "Killed"); c.Reason != "Killed" || c.Message != "" || j.Status.StoppedBy != nil {
		t.Fatalf("old row: %+v %+v", c, j.Status.StoppedBy)
	}
}
