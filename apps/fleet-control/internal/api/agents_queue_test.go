package api

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// The operator group's AgentProfile queue (#3717 point 9): one test per guard.

const apQueue = apisPrefix + "/agentprofiles?awaitingOperatorApproval=true"

type profileList struct {
	Items    []json.RawMessage `json:"items"`
	Metadata struct {
		Continue string `json:"continue"`
	} `json:"metadata"`
}

func (e *apisEnv) queue(query string) profileList {
	e.t.Helper()
	var l profileList
	if err := json.Unmarshal([]byte(e.want(200, "GET", apQueue+query, appOpTok, "")), &l); err != nil {
		e.t.Fatal(err)
	}
	return l
}

func queueNames(t *testing.T, l profileList) []string {
	t.Helper()
	var out []string
	for _, raw := range l.Items {
		var p AgentProfileV1
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Metadata.Name)
	}
	return out
}

// awaitOperator creates name as Autonomous and approves it as the team, so it waits for team copilot.
func (e *apisEnv) awaitOperator(name string) AgentProfileV1 {
	e.t.Helper()
	return e.teamOK(name, decodeProfile(e.t, e.want(201, "POST", apBase, person("A111111"), autonomousJSON(name, ""))))
}

func TestProfileQueue_OnlyOperatorGroup(t *testing.T) {
	e := newApisEnv(t)
	e.awaitOperator("a")
	e.wantReason(403, ReasonNotOperatorTeam, "GET", apQueue, person("A555555"), "")
	// The team list still answers without the parameter.
	e.want(200, "GET", apisPrefix+"/agentprofiles?awaitingApprovalBy=me", person("A555555"), "")
}

func TestProfileQueue_ItemIsOperatorView(t *testing.T) {
	e := newApisEnv(t)
	e.awaitOperator("a")
	l := e.queue("")
	if len(l.Items) != 1 {
		t.Fatalf("items: %d", len(l.Items))
	}
	var got, want any
	_ = json.Unmarshal(l.Items[0], &got)
	_ = json.Unmarshal([]byte(e.want(200, "GET", apBase+"/a/operatorapproval", appOpTok, "")), &want)
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Fatalf("queue item differs from operatorapproval:\n%s\n%s", g, w)
	}
}

func TestProfileQueue_OnlyAwaiting(t *testing.T) {
	e := newApisEnv(t)
	e.want(201, "POST", apBase, person("A111111"), autonomousJSON("noteam", "")) // the team has not approved
	liveProfile(t, e.db, "aksel-studio", "delegated", "", "Read")
	e.publishAutonomous("approved")
	e.awaitOperator("expired")
	e.exec(`UPDATE agent_profile_generations SET created_at = now() - interval '400 days' WHERE name = 'expired'`)
	e.awaitOperator("waiting")
	if got := queueNames(t, e.queue("")); len(got) != 1 || got[0] != "waiting" {
		t.Fatalf("queue: %v", got)
	}
}

// An older generation that waits is not shown once a newer one exists.
func TestProfileQueue_OnlyNewestGeneration(t *testing.T) {
	e := newApisEnv(t)
	e.awaitOperator("a")
	cur := decodeProfile(t, e.want(200, "GET", apBase+"/a", person("A111111"), ""))
	e.want(200, "PUT", apBase+"/a", person("A111111"), strings.Replace(autonomousJSON("a", cur.Metadata.ResourceVersion), `"PVK"`, `"PVK-2"`, 1))
	e.exec(`UPDATE agent_profile_resources SET pending_generation = 1 WHERE name = 'a'`)
	if got := queueNames(t, e.queue("")); len(got) != 0 {
		t.Fatalf("older generation listed: %v", got)
	}
}

func TestProfileQueue_Paging(t *testing.T) {
	e := newApisEnv(t)
	for _, n := range []string{"c", "a", "b"} {
		e.awaitOperator(n)
	}
	var seen []string
	next := ""
	for range 5 {
		q := "&limit=1"
		if next != "" {
			q += "&continue=" + url.QueryEscape(next)
		}
		l := e.queue(q)
		seen = append(seen, queueNames(t, l)...)
		if next = l.Metadata.Continue; next == "" {
			break
		}
	}
	if len(seen) != 3 || seen[0] != "a" || seen[1] != "b" || seen[2] != "c" {
		t.Fatalf("pages: %v", seen)
	}
	for _, q := range []string{"&limit=0", "&limit=201", "&continue=x", "&continue=eyJucyI6IkEiLCJuYW1lIjoiYiJ9"} {
		e.want(400, "GET", apQueue+q, appOpTok, "")
	}
}

func TestProfileQueue_ParameterMustBeTrue(t *testing.T) {
	e := newApisEnv(t)
	e.want(400, "GET", apisPrefix+"/agentprofiles?awaitingOperatorApproval=false", appOpTok, "")
	e.want(400, "GET", apQueue+"&awaitingApprovalBy=me", appOpTok, "")
}

// Repeated or conflicting selectors are refused on both sides of the shared route.
func TestProfileQueue_ConflictingSelectors(t *testing.T) {
	e := newApisEnv(t)
	e.want(400, "GET", apQueue+"&awaitingOperatorApproval=false", appOpTok, "")
	e.srv.profileQueue = nil // as without the operator group
	e.want(400, "GET", apQueue+"&awaitingApprovalBy=me", person("A555555"), "")
	e.want(400, "GET", apisPrefix+"/agentprofiles?awaitingOperatorApproval=%zz&awaitingApprovalBy=me", person("A555555"), "")
}
