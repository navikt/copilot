package api

import (
	"testing"
)

// A submit answers with its own generation, even when another submit commits before the answer is written.
// Red when the answer is read after the commit (setDecision + writeServer / profileObject).
func TestRealPostgresSubmitAnswersOwnGeneration(t *testing.T) {
	e := newApisEnv(t)
	actor := person("A111111")
	race := func(put func()) {
		done := false
		afterSubmitCommit = func() {
			if !done {
				done = true
				put()
			}
		}
		t.Cleanup(func() { afterSubmitCommit = nil })
	}

	race(func() {
		rv := decodeServer(t, e.want(200, "GET", nsBase+"team-a/mcpservers/svc", actor, "")).Metadata.ResourceVersion
		e.want(200, "PUT", nsBase+"team-a/mcpservers/svc", actor, serverJSON("team-a", "svc", rv, "lookup", "search"))
	})
	if got := decodeServer(t, e.want(201, "POST", nsBase+"team-a/mcpservers", actor, serverJSON("team-a", "svc", "", "lookup"))); got.Metadata.Generation != 1 {
		t.Fatalf("server answer has generation %d, want its own 1", got.Metadata.Generation)
	}

	e.publish("team-a", "src", "A111111", "lookup", "search")
	race(func() {
		rv := decodeProfile(t, e.want(200, "GET", nsBase+"team-a/agentprofiles/p", actor, "")).Metadata.ResourceVersion
		e.want(200, "PUT", nsBase+"team-a/agentprofiles/p", actor, profileJSON("team-a", "p", rv, "team-a/src=search"))
	})
	if got := decodeProfile(t, e.want(201, "POST", nsBase+"team-a/agentprofiles", actor, profileJSON("team-a", "p", "", "team-a/src=lookup"))); got.Metadata.Generation != 1 {
		t.Fatalf("profile answer has generation %d, want its own 1", got.Metadata.Generation)
	}
}
