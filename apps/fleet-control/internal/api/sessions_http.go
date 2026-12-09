package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// The agentøkt routes under /apis (#3812 PR2, okter-design part 1, 3, 4, 5 and 14). Who reads what:
//   - metadata: the team (via /fleet or the team's apps), team copilot (the operator team), and the app a
//     Delegated agentøkt was started through;
//   - content (title, message, events, input requests with arguments): Delegated, only the person
//     through the app that started it; Autonomous, the team via /fleet or any of its apps unless the
//     profile says ApproverOnly.
//
// Anyone else gets 404, the same answer as for a name that does not exist. Every content read is audited.

const (
	maxMessageText    = 64 << 10
	eventPageSize     = 500
	ssePoll           = time.Second
	sseKeepAlive      = 15 * time.Second
	sseAccessInterval = 5 * time.Minute
)

// sseRecheck is how often an open stream checks the caller's access again (a var for tests).
var sseRecheck = 30 * time.Second

// liveBindingSQL finds the live workload for a client id ($1) and its published, unrevoked binding with
// principal Delegated. The live index allows one row per client id.
const liveBindingSQL = `SELECT r.namespace, r.name, r.uid::text, r.published_generation, g.spec->'profileRef'->>'name', w.client_id::text, w.cluster, w.app
	FROM workload_binding_workloads w
	JOIN workload_binding_resources r ON r.namespace = w.namespace AND r.name = w.name AND r.published_generation = w.generation
	JOIN workload_binding_generations g ON g.namespace = w.namespace AND g.name = w.name AND g.generation = w.generation
	WHERE w.live AND NOT r.revoked AND g.revoked_at IS NULL AND w.client_id = $1::uuid AND w.principal = 'Delegated' AND NOT ` + bindingStaleSQL

// profileLiveForPrincipal: a Delegated generation g needs every grant live; an Autonomous one has no grants (F155).
var (
	errPrincipalMismatch = stErr(http.StatusForbidden, ReasonPrincipalMismatch, "Agentprofilen er «På vegne av team» og tar ikke imot agentøkter fra en app på vegne av en person.")
	sha256Hex            = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const profileLiveForPrincipal = `(g.spec->>'principal' = 'Autonomous' OR ` + profileGrantsLiveSQL + `)`

// boundBinding is the live WorkloadBinding an app's token resolves to.
type boundBinding struct {
	NS, Name, UID string
	Gen           int
	Profile       string
	ClientID      string
	Cluster, App  string
	// authOnly: the app only carries a team member's decision on an Autonomous agentøkt (part 5); the
	// binding is locked live but the new kjøring does not run under it.
	authOnly bool
}

// sessionScope checks that c may act on agentøkter in ns. A person via /fleet must be a member (404).
// A person through an app needs the app to be a workload in a live Delegated WorkloadBinding in ns
// (401 for an unknown client, 404 for another team). Membership is not required here (part 6.1, 14.13):
// every grant of a Delegated profile reaches its server with the person's own token (part 6.4), so the
// app decides who its users are. Autonomous agentøkter check membership in each handler (contentFor,
// metadataFor, mayDecide). shortcut: no grant uses the app's access yet; when one can, F148 applies to
// that profile again and this needs the profile's grants.
func sessionScope(ctx context.Context, db *DB, c caller, ns string) (*boundBinding, error) {
	if c.ClientID == "" {
		return nil, memberOf(c, ns)
	}
	if !uuidRegex.MatchString(c.ClientID) {
		return nil, stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not a workload in a workload binding")
	}
	var b boundBinding
	err := db.pool.QueryRow(ctx, liveBindingSQL, c.ClientID).Scan(&b.NS, &b.Name, &b.UID, &b.Gen, &b.Profile, &b.ClientID, &b.Cluster, &b.App)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not a workload in a workload binding")
	}
	if err != nil {
		return nil, err
	}
	if b.NS != ns {
		return nil, errV1NotFound
	}
	return &b, nil
}

// SessionProfileRef names the AgentProfile an agentøkt runs under, in the agentøkt's namespace.
type SessionProfileRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// sessionRow is one agent_sessions row with what its status is derived from.
type sessionRow struct {
	UID, NS, Name, ProfileNS, ProfileName string
	ProfileGen                            int64
	Execution                             string
	Title, Message                        *string
	CreatedBy, Orderer                    string
	PersonOid                             *string
	TraceID, Purpose                      string
	LastEventID                           int64
	Runs                                  int
	IdleExpires, Expires, CreatedAt       time.Time
	ClosedAt                              *time.Time
	ClosedReason, StoppedBy               *string
	Visibility, CreatedByAzp              string
	BindingNS, BindingName                *string
	CurrentRun                            *string
	Pending                               bool
	BudgetMicroUSD                        int64
	Paused                                bool
}

// runBudgetUsed is what run r has spent: budget_used_micro_usd is only written when a run ends, so a live run reads its calls.
const runBudgetUsed = `GREATEST(r.budget_used_micro_usd, (SELECT COALESCE(SUM(c.charged_micro_usd), 0)::bigint FROM run_budget_calls c WHERE c.run_uid = r.uid))`

const sessionCols = `s.uid::text, s.namespace, s.name, s.profile_namespace, s.profile_name, s.profile_generation, s.execution,
	s.title, s.message::text, s.created_by::text, s.orderer::text, s.person_oid, s.trace_id, s.purpose, s.last_event_id, s.runs,
	s.idle_expires_at, s.expires_at, s.created_at, s.closed_at, s.closed_reason, s.stopped_by::text, COALESCE(s.visibility, ''), s.created_by_azp,
	s.binding_namespace, s.binding_name,
	(SELECT r.uid::text FROM agent_runs r WHERE r.session_uid = s.uid AND r.state IN ('Queued', 'Running')),
	EXISTS (SELECT 1 FROM agent_input_requests i WHERE i.session_uid = s.uid AND i.state = 'Pending'),
	(SELECT COALESCE(SUM(` + runBudgetUsed + `), 0)::bigint FROM agent_runs r WHERE r.session_uid = s.uid),
	EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || s.namespace))`

func scanSession(row pgx.Row, extra ...any) (sessionRow, error) {
	var s sessionRow
	err := row.Scan(append([]any{&s.UID, &s.NS, &s.Name, &s.ProfileNS, &s.ProfileName, &s.ProfileGen, &s.Execution,
		&s.Title, &s.Message, &s.CreatedBy, &s.Orderer, &s.PersonOid, &s.TraceID, &s.Purpose, &s.LastEventID, &s.Runs,
		&s.IdleExpires, &s.Expires, &s.CreatedAt, &s.ClosedAt, &s.ClosedReason, &s.StoppedBy, &s.Visibility, &s.CreatedByAzp,
		&s.BindingNS, &s.BindingName, &s.CurrentRun, &s.Pending, &s.BudgetMicroUSD, &s.Paused}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errV1NotFound
	}
	return s, err
}

func (d *DB) sessionByName(ctx context.Context, ns, name string, lock bool) (sessionRow, error) {
	q := `SELECT ` + sessionCols + ` FROM agent_sessions s WHERE s.namespace = $1 AND s.name = $2`
	if lock {
		q += ` FOR UPDATE OF s`
	}
	return scanSession(d.pool.QueryRow(ctx, q, ns, name))
}

func (s sessionRow) delegated() bool { return s.PersonOid != nil }

// contentFor is the visibility rule (F173/F177, part 14.11). Delegated: the person, through the app
// that started the agentøkt, and nobody else. Autonomous: a member of the team, via /fleet or through any
// of the team's apps (readableSession has resolved the app to a live binding in the namespace), only when
// the agentøkt stored Team. A row without a stored visibility (older version) shows metadata only.
func (s sessionRow) contentFor(c caller) bool {
	if s.delegated() {
		return c.Oid != "" && s.CreatedByAzp != "" && c.Oid == *s.PersonOid && c.Azp == s.CreatedByAzp
	}
	return c.in(s.NS) && s.Visibility == VisibilityTeam
}

// metadataFor: content readers, and via /fleet the team and team copilot. An app sees what the person started,
// and the team's Autonomous agentøkter for a member, who may decide there (part 5).
func (s sessionRow) metadataFor(c caller, operatorTeam string) bool {
	if s.contentFor(c) {
		return true
	}
	if c.ClientID != "" {
		return !s.delegated() && c.in(s.NS)
	}
	return c.in(s.NS) || (operatorTeam != "" && c.in(operatorTeam))
}

// state derives the agentøkt's condition from stored runs and input requests, never from the harness.
func (s sessionRow) state() (string, string) {
	switch {
	case s.ClosedAt != nil:
		return SessionClosed, *s.ClosedReason
	case s.Pending:
		return SessionInputRequired, SessionInputRequired
	case s.CurrentRun != nil:
		return SessionRunning, SessionRunning
	case s.Paused:
		// Pause stops the kjøring and leaves the agentøkt open (part 2); new messages get 503 KillSwitchOn.
		return SessionIdle, ReasonRunKillSwitch
	}
	return SessionIdle, SessionIdle
}

func (s sessionRow) object(ctx context.Context, content bool) AgentSession {
	state, reason := s.state()
	at := s.CreatedAt
	if s.ClosedAt != nil {
		at = *s.ClosedAt
	}
	created := s.CreatedAt
	out := AgentSession{
		APIVersion: apiGroupVersion, Kind: "AgentSession",
		Metadata: ObjectMeta{Name: s.Name, Namespace: s.NS, UID: s.UID, CreationTimestamp: &created},
		Spec:     AgentSessionSpec{AgentProfile: SessionProfileRef{Kind: "AgentProfile", Name: s.ProfileName}, Execution: s.Execution},
		Status: AgentSessionStatus{
			Conditions:        []Condition{{Type: state, Status: "True", Reason: reason, ObservedGeneration: 1, LastTransitionTime: at}},
			ProfileGeneration: s.ProfileGen,
			Runs:              s.Runs,
			Budget:            SessionBudget{UsedUSD: float64(s.BudgetMicroUSD) / 1e6, LimitUSD: float64(purposeLimits[s.Purpose].Session) / 1e6},
			IdleExpiresAt:     s.IdleExpires,
			ExpiresAt:         s.Expires,
			TraceID:           s.TraceID,
			Purpose:           s.Purpose,
		},
	}
	if s.LastEventID > 0 {
		out.Status.LastEventID = strconv.FormatInt(s.LastEventID, 10)
	}
	if s.CurrentRun != nil {
		out.Status.CurrentRun = *s.CurrentRun
	}
	out.Status.CreatedBy, out.Status.Orderer, out.Status.StoppedBy = storedActor(ctx, s.CreatedBy), storedActor(ctx, s.Orderer), nil
	if s.StoppedBy != nil {
		out.Status.StoppedBy = storedActor(ctx, *s.StoppedBy)
	}
	if content {
		if s.Title != nil {
			out.Spec.Title = *s.Title
		}
		if s.Message != nil {
			out.Spec.Message = &SessionMessage{}
			_ = json.Unmarshal([]byte(*s.Message), out.Spec.Message)
		}
	}
	return out
}

func storedActor(ctx context.Context, raw string) *Actor {
	var a struct {
		Kind, Name, ClientID, Team, Oid string
	}
	if json.Unmarshal([]byte(raw), &a) != nil || a.Kind == "" {
		return nil
	}
	if a.Kind == "User" {
		return newActor(ctx, "User", "", a.Oid, "", a.Team)
	}
	return &Actor{Kind: a.Kind, Name: a.Name, ClientID: a.ClientID, Team: a.Team}
}

// sessionActor is how a caller is stored on an agentøkt: never a NAVident. The oid stays in the row so the
// API can mark the caller's own, and is never sent.
func sessionActor(c caller, ns string) map[string]string {
	a := map[string]string{"kind": "User", "team": ns, "oid": c.Oid}
	if c.ClientID != "" {
		a["clientID"] = c.ClientID
	}
	return a
}

func sessionAudit(ctx context.Context, q pgx.Tx, c caller, action string, s sessionRow, runUID string, detail map[string]any) error {
	return store.InsertAudit(ctx, q, store.AuditRow{Actor: c.Ident, ActorKind: c.actor().Kind, ActorOid: c.Oid, ActorClientID: cmp.Or(c.ClientID, c.Azp),
		Action: action, ResourceKind: "AgentSession", Namespace: s.NS, Name: s.Name, SessionUID: s.UID, RunUID: runUID, TraceID: s.TraceID,
		Detail: auditRequestDetail(ctx, detail)})
}

// auditContentRead records one read of an agentøkt's content (who, what, when).
func (d *DB) auditContentRead(ctx context.Context, c caller, s sessionRow, what string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		return sessionAudit(ctx, tx, c, "session_content_read", s, "", map[string]any{"read": what})
	})
}

// closeSessionExtras finishes closing an agentøkt: pending input requests expire (part 2) and the stream
// gets session.closed, which ends every open SSE connection. Every close leaves a session_closed audit row.
func closeSessionExtras(ctx context.Context, tx pgx.Tx, by caller, sessionUID, reason string) error {
	if _, err := tx.Exec(ctx, `UPDATE agent_input_requests SET state = 'Expired' WHERE session_uid = $1 AND state = 'Pending'`, sessionUID); err != nil {
		return err
	}
	var s sessionRow
	if err := tx.QueryRow(ctx, `SELECT namespace, name, uid::text, trace_id FROM agent_sessions WHERE uid = $1`, sessionUID).Scan(&s.NS, &s.Name, &s.UID, &s.TraceID); err != nil {
		return err
	}
	if err := sessionAudit(ctx, tx, by, "session_closed", s, "", map[string]any{"reason": reason}); err != nil {
		return err
	}
	return appendEvent(ctx, tx, sessionUID, "", "session.closed", map[string]any{"reason": reason})
}

// appendEvent stores one event; ids only grow per agentøkt (part 3).
func appendEvent(ctx context.Context, tx pgx.Tx, sessionUID, runUID, typ string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH n AS (UPDATE agent_sessions SET last_event_id = last_event_id + 1 WHERE uid = $1 RETURNING last_event_id)
		INSERT INTO agent_session_events (session_uid, id, run_uid, type, source, data) SELECT $1, n.last_event_id, NULLIF($2, '')::uuid, $3, 'Fleet', $4::jsonb FROM n`,
		sessionUID, runUID, typ, string(raw))
	return err
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func newTraceID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

// runDeadline is the profile generation's spec.runDeadline, or the platform default. Submit validates it;
// a stored value outside 5m to 24h (an unvalidated spec in the database) also falls back, with a warning.
func (d *DB) runDeadline(prof AgentProfileSpec) time.Duration {
	if prof.RunDeadline == "" {
		return d.maxRuntimeOrDefault()
	}
	v, err := time.ParseDuration(prof.RunDeadline)
	if err != nil || v < minRunDeadline || v > maxRunDeadline {
		slog.Warn("stored spec.runDeadline out of range; using the platform default", "runDeadline", prof.RunDeadline)
		return d.maxRuntimeOrDefault()
	}
	return v
}

// sessionRunDeadline reads the deadline from the generation the agentøkt is locked to, not the profile now.
func (d *DB) sessionRunDeadline(ctx context.Context, s sessionRow) (time.Duration, error) {
	var raw string
	if err := d.pool.QueryRow(ctx, `SELECT spec::text FROM agent_profile_generations WHERE namespace = $1 AND name = $2 AND generation = $3`,
		s.ProfileNS, s.ProfileName, s.ProfileGen).Scan(&raw); err != nil {
		return 0, err
	}
	var prof AgentProfileSpec
	if err := json.Unmarshal([]byte(raw), &prof); err != nil {
		return 0, err
	}
	return d.runDeadline(prof), nil
}

// runToken exchanges and seals the person's fresh token for a new kjøring of a Delegated agentøkt, before
// any lock. nil when no token is stored: Autonomous (no MCP, F155) or the store off.
func (s *server) runToken(ctx context.Context, r *http.Request, sess sessionRow, c caller, runUID string, deadline time.Time) *sealedToken {
	if !sess.delegated() || s.orderer == nil || c.Oid != *sess.PersonOid {
		return nil
	}
	st := s.orderer.prepare(ctx, r.Header.Get("Authorization"), runUID, c.Oid, deadline)
	return &st
}

// lockSwitchAndCheck takes the kill-switch lock shared (SetKillSwitch takes it exclusively) and refuses
// while a switch covers ns.
func lockSwitchAndCheck(ctx context.Context, tx pgx.Tx, ns string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
		return err
	}
	var on bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_kill_switches WHERE scope IN ('global', 'team:' || $1))`, ns).Scan(&on); err != nil {
		return err
	}
	if on {
		return stErr(http.StatusServiceUnavailable, ReasonKillSwitchOn, "the kill switch is on for %s", ns)
	}
	return nil
}

// checkProfileLive refuses a new kjøring when the agentøkt's profile generation is no longer the live one.
func checkProfileLive(ctx context.Context, tx pgx.Tx, s sessionRow) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_profile_resources WHERE namespace = $1 AND name = $2 FOR UPDATE`, s.ProfileNS, s.ProfileName); err != nil {
		return err
	}
	var live bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (`+orderableProfileSQL+profileLiveForPrincipal+` AND r.namespace = $1 AND r.name = $2 AND g.generation = $3)`,
		s.ProfileNS, s.ProfileName, s.ProfileGen).Scan(&live); err != nil {
		return err
	}
	if !live {
		return conflict("", ReasonProfileChanged, "agent profile %s has changed or is no longer live; start a new agentøkt", s.ProfileName)
	}
	return nil
}

// startRun queues a kjøring of s in tx and stores the person's token on it, if any (part 6).
func startRun(ctx context.Context, tx pgx.Tx, c caller, s sessionRow, runUID, trigger, inputRequest string, deadline time.Time, tok *sealedToken) error {
	if _, err := tx.Exec(ctx, `INSERT INTO agent_runs (uid, session_uid, n, trigger, input_request, profile_generation, deadline)
		VALUES ($1, $2, $3, $4, NULLIF($5, '')::uuid, $6, $7)`, runUID, s.UID, s.Runs+1, trigger, inputRequest, s.ProfileGen, deadline); err != nil {
		return err
	}
	// Rechecked here: an expired agentøkt never gets its idle time back.
	tag, err := tx.Exec(ctx, `UPDATE agent_sessions s SET runs = runs + 1, idle_expires_at = LEAST(now() + $2 * interval '1 second', expires_at) WHERE uid = $1 AND NOT `+sessionExpiredSQL,
		s.UID, int64(sessionIdleTTL/time.Second))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("", ReasonSessionExpired, "agentøkt %s has expired; start a new agentøkt", s.Name)
	}
	if tok != nil {
		// The oid is the agentøkt's person, never the caller's: runToken refuses a token for anyone else.
		if err := tok.persist(ctx, tx, runUID, *s.PersonOid); err != nil {
			return err
		}
	}
	return runAudit(ctx, tx, c, "run_created", runUID, map[string]any{"trigger": trigger})
}

func (s *server) listSessions(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if c.ClientID != "" {
		if _, err := sessionScope(r.Context(), db, c, ns); err != nil {
			return err
		}
	} else if !c.in(ns) && (s.operatorTeam == "" || !c.in(s.operatorTeam)) {
		return errV1NotFound
	}
	limit, after, err := parseNamespacedPage(r)
	if err != nil {
		return err
	}
	// An app lists what the person started through it and, for a member, the team's Autonomous agentøkter;
	// via /fleet the team and team copilot list all, as metadata. Filtered in SQL before LIMIT, so pages stay full.
	rows, err := db.pool.Query(r.Context(), `SELECT `+sessionCols+` FROM agent_sessions s
		WHERE s.namespace = $1 AND s.name > $2 AND ($3 = '' OR (s.person_oid IS NULL AND $6) OR (s.created_by_azp = $3 AND s.person_oid = $5)) ORDER BY s.name LIMIT $4`, ns, after.Name, c.ClientID, limit+1, c.Oid, c.in(ns))
	if err != nil {
		return err
	}
	sessions, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (sessionRow, error) { return scanSession(row) })
	if err != nil {
		return err
	}
	items := make([]AgentSession, 0, len(sessions))
	for _, sess := range sessions {
		if sess.metadataFor(c, s.operatorTeam) {
			items = append(items, sess.object(r.Context(), false))
		}
	}
	writeList(w, "AgentSessionList", items[:min(len(items), limit)], len(sessions) > limit, func(a AgentSession) serverCursor { return metaKey(a.Metadata) })
	return nil
}

// readableSession finds ns/name for c: 404 unless c may see its metadata.
func (s *server) readableSession(ctx context.Context, db *DB, c caller, ns, name string, lock bool) (sessionRow, error) {
	if c.ClientID != "" {
		if _, err := sessionScope(ctx, db, c, ns); err != nil {
			return sessionRow{}, err
		}
	}
	sess, err := db.sessionByName(ctx, ns, name, lock)
	if err == nil && !sess.metadataFor(c, s.operatorTeam) {
		return sessionRow{}, errV1NotFound
	}
	return sess, err
}

func (s *server) getSession(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx := r.Context()
	sess, err := s.readableSession(ctx, db, c, r.PathValue("namespace"), r.PathValue("name"), false)
	if err != nil {
		return err
	}
	content := sess.contentFor(c)
	if content {
		if err = db.auditContentRead(ctx, c, sess, "session"); err != nil {
			return err
		}
	}
	writeObject(w, http.StatusOK, sess.object(ctx, content))
	return nil
}

func validMessage(m SessionMessage) error {
	if strings.TrimSpace(m.Text) == "" || len(m.Text) > maxMessageText {
		return invalid("spec.message.text", "must be 1 to %d bytes", maxMessageText)
	}
	if len(m.Attachments) > 0 {
		return invalid("spec.message.attachments", "attachments are not supported yet")
	}
	return nil
}

func (s *server) createSession(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, ns := r.Context(), r.PathValue("namespace")
	b, err := sessionScope(ctx, db, c, ns)
	if err != nil {
		return err
	}
	// Status, purpose included, is never read from the client: fleet-control sets it.
	in, err := decodeResource[AgentSessionSpec](w, r, "AgentSession", ns, "")
	if err != nil {
		return err
	}
	spec := in.Spec
	ref := spec.AgentProfile
	switch {
	case ref.Kind == "AgentProfileDraft":
		return refuse(http.StatusBadRequest, ReasonBadRequest, "spec.agentProfile.kind: an AgentProfileDraft cannot run; publish it as an AgentProfile first")
	case ref.Kind != "AgentProfile" || !dnsLabelRegex.MatchString(ref.Name):
		return invalid("spec.agentProfile", "must be {kind: AgentProfile, name: <profile in %s>}", ns)
	case b != nil && ref.Name != b.Profile:
		return invalid("spec.agentProfile", "must be the agent profile of the app's workload binding, %s", b.Profile)
	case spec.Execution != "" && spec.Execution != "Sandbox":
		return invalid("spec.execution", "only Sandbox is supported")
	case utf8.RuneCountInString(spec.Title) > 200:
		return invalid("spec.title", "at most 200 characters")
	}
	if spec.Message == nil {
		return invalid("spec.message.text", "is required")
	}
	if err = validMessage(*spec.Message); err != nil {
		return err
	}
	idem, err := readWriteIdempotency(r, c, http.StatusCreated, in)
	if err != nil {
		return err
	}
	var gen int64
	var raw string
	err = db.pool.QueryRow(ctx, orderableProfileSQL+profileLiveForPrincipal+` AND r.namespace = $1 AND r.name = $2`, ns, ref.Name).
		Scan(new(string), new(string), &gen, &raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("spec.agentProfile", "%s is not a published agent profile with active grants", ref.Name)
		}
		return err
	}
	var prof AgentProfileSpec
	if err = json.Unmarshal([]byte(raw), &prof); err != nil {
		return err
	}
	sess := sessionRow{NS: ns, Name: in.Metadata.Name, ProfileNS: ns, ProfileName: ref.Name, ProfileGen: gen, UID: newUUID(), TraceID: newTraceID()}
	var visibility *string
	switch prof.Principal {
	case PrincipalDelegated:
		sess.PersonOid = &c.Oid
	case PrincipalAutonomous:
		if b != nil {
			return errPrincipalMismatch
		}
		v := cmp.Or(prof.SessionVisibility, VisibilityTeam)
		visibility = &v
	default:
		return errPrincipalMismatch
	}
	if c.Oid == "" || c.Azp == "" {
		return stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "the token's oid or azp is unknown")
	}
	runUID := newUUID()
	if done, earlyErr := idem.early(ctx, db, w); done || earlyErr != nil {
		return earlyErr
	}
	deadline := time.Now().Add(db.runDeadline(prof))
	tok := s.runToken(ctx, r, sess, c, runUID, deadline)
	actor, _ := json.Marshal(sessionActor(c, ns))
	orderer := actor
	if b != nil {
		orderer, _ = json.Marshal(map[string]string{"kind": "Application", "clientID": c.ClientID, "team": ns})
	}
	msg, _ := json.Marshal(spec.Message)
	var created AgentSession
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if replayed, replayErr := idem.replay(ctx, tx); replayed || replayErr != nil {
			return replayErr
		}
		if err = lockSwitchAndCheck(ctx, tx, ns); err != nil {
			return err
		}
		if b != nil {
			if err = lockLiveBinding(ctx, tx, b); err != nil {
				return err
			}
		}
		if err = checkProfileLive(ctx, tx, sess); err != nil {
			return err
		}
		var bindingNS, bindingName *string
		if b != nil {
			bindingNS, bindingName = &b.NS, &b.Name
		}
		tag, insErr := tx.Exec(ctx, `INSERT INTO agent_sessions (uid, namespace, name, profile_namespace, profile_name, profile_generation, title, message,
				created_by, orderer, person_oid, trace_id, purpose, idle_expires_at, expires_at, visibility, created_by_azp, binding_namespace, binding_name)
			VALUES ($1, $2, $3, $2, $4, $5, NULLIF($6, ''), $7::jsonb, $8::jsonb, $9::jsonb, $10, $11, 'Production',
				now() + $12 * interval '1 second', now() + $13 * interval '1 second', $14, $15, $16, $17)
			ON CONFLICT (namespace, name) DO NOTHING`,
			sess.UID, ns, sess.Name, ref.Name, gen, spec.Title, string(msg), string(actor), string(orderer), sess.PersonOid, sess.TraceID,
			int64(sessionIdleTTL/time.Second), int64(sessionLifetime/time.Second), visibility, c.Azp, bindingNS, bindingName)
		if insErr != nil {
			return insErr
		}
		if tag.RowsAffected() == 0 {
			// One answer whoever owns the name, so nobody learns more than that it is taken.
			return &statusError{code: http.StatusConflict, reason: ReasonAlreadyExists, msg: "an agentøkt named " + sess.Name + " exists in " + ns}
		}
		if err = appendEvent(ctx, tx, sess.UID, "", "message.completed", map[string]any{"role": "user", "text": spec.Message.Text}); err != nil {
			return err
		}
		if err = startRun(ctx, tx, c, sess, runUID, TriggerCreate, "", deadline, tok); err != nil {
			return err
		}
		if err = sessionAudit(ctx, tx, c, "session_created", sess, runUID, map[string]any{"agentProfile": ns + "/" + ref.Name, "generation": gen}); err != nil {
			return err
		}
		row, rowErr := scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM agent_sessions s WHERE s.namespace = $1 AND s.name = $2`, ns, sess.Name))
		if rowErr != nil {
			return rowErr
		}
		created = row.object(ctx, row.contentFor(c))
		return idem.store(ctx, tx, created)
	})
	if err == nil {
		idem.write(w, http.StatusCreated, created)
	}
	return err
}

func runRef(s sessionRow, runUID string) map[string]any {
	return map[string]any{"apiVersion": apiGroupVersion, "kind": "AgentRun", "metadata": map[string]string{"name": runName(s.Name, s.Runs+1), "namespace": s.NS, "uid": runUID}}
}

// sessionExpiredSQL is true once the agentøkt has passed its idle or total lifetime (F175). Both columns are NOT NULL.
const sessionExpiredSQL = `(s.idle_expires_at <= clock_timestamp() OR s.expires_at <= clock_timestamp())`

// actableSession locks ns/name for a write that starts a kjøring; a closed or expired agentøkt is 409.
func actableSession(ctx context.Context, tx pgx.Tx, ns, name string) (sessionRow, error) {
	var expired bool
	sess, err := scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+`, `+sessionExpiredSQL+` FROM agent_sessions s WHERE s.namespace = $1 AND s.name = $2 FOR UPDATE OF s`, ns, name), &expired)
	if err != nil {
		return sess, err
	}
	if sess.ClosedAt != nil {
		return sess, conflict("", ReasonConflict, "agentøkt %s is closed", name)
	}
	if expired {
		return sess, conflict("", ReasonSessionExpired, "agentøkt %s has expired; start a new agentøkt", name)
	}
	return sess, nil
}

// lockForRun takes the locks a new kjøring needs, in the order create, publish and revoke take them: the
// kill-switch lock, the app's binding (rechecked live and still on this profile), the profile (rechecked
// live at the agentøkt's generation), then the agentøkt row. Under the agentøkt lock no other run can start.
func lockForRun(ctx context.Context, tx pgx.Tx, b *boundBinding, peek sessionRow) (sessionRow, error) {
	if err := lockSwitchAndCheck(ctx, tx, peek.NS); err != nil {
		return peek, err
	}
	if b != nil {
		if err := lockLiveBinding(ctx, tx, b); err != nil {
			return peek, err
		}
		if b.authOnly {
			b = nil
		}
	}
	if err := checkProfileLive(ctx, tx, peek); err != nil {
		return peek, err
	}
	if err := lockSessionTurn(ctx, tx, peek.UID); err != nil {
		return peek, err
	}
	sess, err := actableSession(ctx, tx, peek.NS, peek.Name)
	if err == nil && sess.UID != peek.UID {
		err = errV1NotFound
	}
	if err != nil {
		return sess, err
	}
	// A follow-up runs under the binding stored on the locked agentøkt at create, not whatever binds the app
	// now: an agentøkt started through an app never continues without it, one started directly never through one.
	stored := sess.BindingNS != nil || sess.BindingName != nil
	if stored != (b != nil) || (stored && (sess.BindingNS == nil || sess.BindingName == nil || *sess.BindingNS != b.NS || *sess.BindingName != b.Name)) {
		return sess, stErr(http.StatusForbidden, ReasonBindingNotReady, "the agentøkt continues only through the workload binding it was started under")
	}
	if b != nil && b.Profile != sess.ProfileName {
		return sess, stErr(http.StatusForbidden, ReasonBindingNotReady, "workload binding %s now binds this app to another agent profile", b.Name)
	}
	return sess, nil
}

// lockSessionTurn serializes everything that starts or stops a kjøring of one agentøkt, before any of them
// reads its runs: a start and a stop never interleave, and the row locks after it keep the documented order.
func lockSessionTurn(ctx context.Context, tx pgx.Tx, sessionUID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('fleet-control/session:' || $1, 0))`, sessionUID)
	return err
}

// lockLiveBinding locks the app's binding and refuses if it no longer binds the app at the same generation.
func lockLiveBinding(ctx context.Context, tx pgx.Tx, b *boundBinding) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workload_binding_resources WHERE namespace = $1 AND name = $2 FOR UPDATE`, b.NS, b.Name); err != nil {
		return err
	}
	var bound bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (`+liveBindingSQL+` AND r.uid = $2::uuid AND r.published_generation = $3)`, b.ClientID, b.UID, b.Gen).Scan(&bound); err != nil {
		return err
	}
	if !bound {
		return stErr(http.StatusForbidden, ReasonBindingNotReady, "workload binding %s no longer binds this app", b.Name)
	}
	return nil
}

func (s *server) postMessage(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, ns, name := r.Context(), r.PathValue("namespace"), r.PathValue("name")
	b, err := sessionScope(ctx, db, c, ns)
	if err != nil {
		return err
	}
	var m SessionMessage
	if err = decodeBody(w, r, &m); err != nil {
		return err
	}
	if err = validMessage(m); err != nil {
		return err
	}
	idem, err := readWriteIdempotency(r, c, http.StatusAccepted, m)
	if err != nil {
		return err
	}
	peek, err := db.sessionByName(ctx, ns, name, false)
	if err != nil {
		return err
	}
	// Delegated: the person, through the app that started it. Autonomous: a member of the team via /fleet;
	// an app reads it and carries decisions, but never continues it.
	// Autonomous continues only when the agentøkt stored Team; ApproverOnly or none (older row) fails closed (F177).
	if (!peek.contentFor(c) && (peek.delegated() || !c.in(ns))) || (!peek.delegated() && (c.ClientID != "" || peek.Visibility != VisibilityTeam)) {
		return errV1NotFound
	}
	if done, earlyErr := idem.early(ctx, db, w); done || earlyErr != nil {
		return earlyErr
	}
	runUID := newUUID()
	runFor, err := db.sessionRunDeadline(ctx, peek)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(runFor)
	tok := s.runToken(ctx, r, peek, c, runUID, deadline)
	var sess sessionRow
	var ref map[string]any
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if replayed, replayErr := idem.replay(ctx, tx); replayed || replayErr != nil {
			return replayErr
		}
		if sess, err = lockForRun(ctx, tx, b, peek); err != nil {
			return err
		}
		switch {
		case sess.CurrentRun != nil:
			return conflict("", ReasonRunInProgress, "a kjøring is in progress; interrupt it or wait")
		case sess.Pending:
			return conflict("", ReasonConflict, "an input request is waiting for a decision")
		}
		if err = startRun(ctx, tx, c, sess, runUID, TriggerMessage, "", deadline, tok); err != nil {
			return err
		}
		// spec.message stays the first message (spec is locked); later turns live in the event stream.
		if err = appendEvent(ctx, tx, sess.UID, runUID, "message.completed", map[string]any{"role": "user", "text": m.Text}); err != nil {
			return err
		}
		ref = runRef(sess, runUID)
		return idem.store(ctx, tx, ref)
	})
	if err == nil {
		idem.write(w, http.StatusAccepted, ref)
	}
	return err
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// DecisionRequest is POST .../inputrequests/{id}/decision.
type DecisionRequest struct {
	Decision      string `json:"decision"`
	Reason        string `json:"reason,omitempty"`
	ArgumentsHash string `json:"argumentsHash"`
}

// decideInput answers a pending input request (part 5, 14.12, 14.14). The approval is bound to the
// arguments hash the app showed and to the new kjøring it starts. Delegated: the person behind the agentøkt
// through the app that started it; the fresh token is stored on the new kjøring. Autonomous: a member of
// the profile's team now, with their own person token; it authorizes only and is never stored.
func (s *server) decideInput(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, ns, name, id := r.Context(), r.PathValue("namespace"), r.PathValue("name"), r.PathValue("id")
	if !uuidRegex.MatchString(id) {
		return errV1NotFound
	}
	b, err := sessionScope(ctx, db, c, ns)
	if err != nil {
		return err
	}
	var req DecisionRequest
	if err = decodeBody(w, r, &req); err != nil {
		return err
	}
	if (req.Decision != "Approve" && req.Decision != "Reject") || utf8.RuneCountInString(req.Reason) > 500 || !sha256Hex.MatchString(req.ArgumentsHash) {
		return stErr(http.StatusBadRequest, ReasonBadRequest, "decision must be Approve or Reject, reason at most 500 characters, argumentsHash 64 lowercase hex")
	}
	idem, err := readWriteIdempotency(r, c, http.StatusOK, req)
	if err != nil {
		return err
	}
	peek, err := db.sessionByName(ctx, ns, name, false)
	if err != nil {
		return err
	}
	var policy string
	if err = db.pool.QueryRow(ctx, `SELECT approver_policy FROM agent_input_requests WHERE id = $1 AND session_uid = $2`, id, peek.UID).Scan(&policy); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errV1NotFound
		}
		return err
	}
	if err = mayDecide(peek, policy, c); err != nil {
		return err
	}
	if policy == "ProfileTeam" {
		// mayDecide has required the team's app: it authorizes the member, and the kjøring runs without it.
		b.authOnly = true
	}
	if done, earlyErr := idem.early(ctx, db, w); done || earlyErr != nil {
		return earlyErr
	}
	runUID := newUUID()
	runFor, err := db.sessionRunDeadline(ctx, peek)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(runFor)
	var tok *sealedToken
	if policy == "SessionPrincipal" {
		// The approved call runs as the person: without a sealed token the approval would be spent for nothing.
		tok = s.runToken(ctx, r, peek, c, runUID, deadline)
		if tok != nil && tok.cause == causeTokenTooShort {
			return stErr(http.StatusUnauthorized, ReasonTokenTooShort, "the token has under 10 minutes left; get a new token and try again")
		}
		if tok == nil || tok.cause != "" {
			return stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "the person's token for the approved call could not be stored; try again")
		}
	}
	var sess sessionRow
	var answer map[string]any
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if replayed, replayErr := idem.replay(ctx, tx); replayed || replayErr != nil {
			return replayErr
		}
		if sess, err = lockForRun(ctx, tx, b, peek); err != nil {
			return err
		}
		var state, hash, lockedPolicy string
		var gen int64
		if err = tx.QueryRow(ctx, `SELECT state, arguments_hash, profile_generation, approver_policy FROM agent_input_requests WHERE id = $1 AND session_uid = $2 FOR UPDATE`, id, sess.UID).
			Scan(&state, &hash, &gen, &lockedPolicy); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errV1NotFound
			}
			return err
		}
		switch {
		case lockedPolicy != policy:
			return errV1NotFound
		case state != "Pending":
			return conflict("", ReasonConflict, "the input request is %s, not Pending", state)
		case hash != req.ArgumentsHash:
			return conflict("argumentsHash", ReasonConflict, "argumentsHash is not the hash of the request's arguments; read the request again")
		case gen != sess.ProfileGen:
			return conflict("", ReasonProfileChanged, "the agent profile changed after the request; start again")
		case sess.CurrentRun != nil:
			return conflict("", ReasonRunInProgress, "a kjøring is in progress")
		}
		if err = startRun(ctx, tx, c, sess, runUID, TriggerDecision, id, deadline, tok); err != nil {
			return err
		}
		decided, _ := json.Marshal(sessionActor(c, ns))
		if _, err = tx.Exec(ctx, `UPDATE agent_input_requests SET state = $2, decision = $3, decision_reason = NULLIF($4, ''), decided_by = $5::jsonb,
			decided_at = now(), approved_for_run = $6 WHERE id = $1`, id, map[string]string{"Approve": "Approved", "Reject": "Rejected"}[req.Decision], req.Decision, req.Reason, string(decided), runUID); err != nil {
			return err
		}
		if err = appendEvent(ctx, tx, sess.UID, runUID, "input.resolved", map[string]any{"inputRequest": id, "decision": req.Decision}); err != nil {
			return err
		}
		if err = sessionAudit(ctx, tx, c, "input_request_decided", sess, runUID, map[string]any{"inputRequest": id, "decision": req.Decision, "approverPolicy": policy}); err != nil {
			return err
		}
		answer = map[string]any{"inputRequest": map[string]string{"id": id, "decision": req.Decision}, "run": runRef(sess, runUID)}
		return idem.store(ctx, tx, answer)
	})
	if err == nil {
		idem.write(w, http.StatusOK, answer)
	}
	return err
}

// mayDecide is who may answer: the stored approverPolicy, not the profile's type now (part 5).
func mayDecide(s sessionRow, policy string, c caller) error {
	switch policy {
	case "SessionPrincipal":
		if !s.delegated() {
			return errV1NotFound
		}
		// Approval happens in the team's app, never in /fleet (part 5, 14.11).
		if c.ClientID != "" && c.Oid == *s.PersonOid && c.Azp == s.CreatedByAzp {
			return nil
		}
		if c.Oid == *s.PersonOid {
			// The person, through another app or /fleet: approval happens in the app that started it.
			return stErr(http.StatusForbidden, ReasonForbidden, "answer this request in the app that started the agentøkt")
		}
	case "ProfileTeam":
		if s.delegated() {
			return errV1NotFound
		}
		// Membership now, from this request's team lookup; apisFor has already refused an app token.
		if !c.in(s.NS) {
			return errV1NotFound
		}
		// A row an older version wrote without visibility is not decided on (fail closed).
		if s.Visibility != VisibilityTeam && s.Visibility != VisibilityApproverOnly {
			return errV1NotFound
		}
		// /fleet is for reading (part 5): approval happens in the team's app.
		if c.ClientID == "" {
			return stErr(http.StatusForbidden, ReasonForbidden, "answer this request in the team's app, not in /fleet")
		}
		if !s.notStarter(c) {
			return stErr(http.StatusForbidden, ReasonForbidden, "another member of the team must answer a request in an agentøkt you started")
		}
		return nil
	}
	return errV1NotFound
}

// notStarter is F181: the caller has an oid and is not the person who started the agentøkt.
func (s sessionRow) notStarter(c caller) bool {
	var by struct{ Oid string }
	return json.Unmarshal([]byte(s.CreatedBy), &by) == nil && by.Oid != "" && c.Oid != "" && by.Oid != c.Oid
}

// TerminationRequest is POST .../termination.
type TerminationRequest struct {
	Mode   string `json:"mode"`
	Reason string `json:"reason,omitempty"`
}

// stopSession serves interruption (the running kjøring stops, the agentøkt goes on) and termination
// (the agentøkt closes for good). Metadata readers may stop: the person, the app, the team, team copilot.
func (s *server) stopSession(terminate bool) apisHandler {
	return func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
		ctx, ns, name := r.Context(), r.PathValue("namespace"), r.PathValue("name")
		var req TerminationRequest
		if err := decodeBody(w, r, &req); err != nil {
			return err
		}
		closed := map[string]string{"Cancel": "Cancelled", "Kill": "Killed"}[req.Mode]
		if (terminate && closed == "") || (!terminate && req.Mode != "") || utf8.RuneCountInString(req.Reason) > 500 {
			return stErr(http.StatusBadRequest, ReasonBadRequest, "termination takes mode Cancel or Kill, interruption no mode; reason at most 500 characters")
		}
		sess, err := s.readableSession(ctx, db, c, ns, name, false)
		if err != nil {
			return err
		}
		// An app stops only what the person started through it; the team's Autonomous agentøkter it may read.
		if c.ClientID != "" && !sess.delegated() {
			return errV1NotFound
		}
		by := mustJSON(sessionActor(c, ns))
		err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			// Lock order: the kill-switch lock, then agent_runs rows, then agent_sessions rows.
			if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
				return err
			}
			if err = lockSessionTurn(ctx, tx, sess.UID); err != nil {
				return err
			}
			var run string
			err = tx.QueryRow(ctx, `SELECT uid::text FROM agent_runs WHERE session_uid = $1 AND state IN ('Queued', 'Running') FOR UPDATE`, sess.UID).Scan(&run)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			// shortcut: Cancel ends the kjøring at once like Kill; the adapter's 30 s to save state comes with the runtime's cancel delivery.
			if run != "" {
				if _, err = tx.Exec(ctx, `UPDATE agent_runs SET stopped_by = $2::jsonb WHERE uid = $1`, run, by); err != nil {
					return err
				}
				if _, err = endRun(ctx, tx, c, run, RunFailed, ReasonRunInterrupted, req.Reason, nil); err != nil {
					return err
				}
			}
			if terminate {
				tag, updErr := tx.Exec(ctx, `UPDATE agent_sessions SET closed_at = now(), closed_reason = $2, stopped_by = $3::jsonb WHERE uid = $1 AND closed_at IS NULL`, sess.UID, closed, by)
				if updErr != nil {
					return updErr
				}
				if tag.RowsAffected() == 1 {
					if err = closeSessionExtras(ctx, tx, c, sess.UID, closed); err != nil {
						return err
					}
				}
			}
			return sessionAudit(ctx, tx, c, map[bool]string{true: "session_terminated", false: "session_interrupted"}[terminate], sess, run, map[string]any{"mode": req.Mode, "reason": req.Reason})
		})
		if err != nil {
			return err
		}
		uid := sess.UID
		sess, err = db.sessionByName(ctx, ns, name, false)
		if err == nil && sess.UID != uid {
			// Retention deleted it and the name was taken again: never answer with another agentøkt.
			err = errV1NotFound
		}
		if err == nil {
			writeObject(w, http.StatusOK, sess.object(ctx, false))
		}
		return err
	}
}

// SessionEvent is the envelope of part 3.
type SessionEvent struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Time    time.Time       `json:"time"`
	Session string          `json:"session"`
	Run     string          `json:"run,omitempty"`
	TraceID string          `json:"traceID"`
	Source  string          `json:"source"`
	Data    json.RawMessage `json:"data"`
	id      int64
}

// eventsAfter reads at most limit events of one agentøkt after id; the session uid is in every query, so a
// stream never sees another agentøkt's events.
func (d *DB) eventsAfter(ctx context.Context, s sessionRow, after int64, limit int) ([]SessionEvent, error) {
	rows, err := d.pool.Query(ctx, `SELECT id, type, created_at, COALESCE(run_uid::text, ''), source, data::text FROM agent_session_events
		WHERE session_uid = $1 AND id > $2 ORDER BY id LIMIT $3`, s.UID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (SessionEvent, error) {
		e := SessionEvent{Session: s.UID, TraceID: s.TraceID}
		var data string
		err := row.Scan(&e.id, &e.Type, &e.Time, &e.Run, &e.Source, &data)
		e.ID, e.Data = strconv.FormatInt(e.id, 10), json.RawMessage(data)
		return e, err
	})
}

// eventKept is nil for no cursor or a stored id. An id that is not stored (replaced deltas, retention, or never
// sent) is 410 EventsExpired: the app reads the agentøkt again (part 3).
func (d *DB) eventKept(ctx context.Context, s sessionRow, after int64) error {
	if after == 0 {
		return nil
	}
	var kept bool
	if err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_session_events WHERE session_uid = $1 AND id = $2)`, s.UID, after).Scan(&kept); err != nil {
		return err
	}
	if !kept {
		return stErr(http.StatusGone, ReasonEventsExpired, "event %d is no longer stored; read the agentøkt again", after)
	}
	return nil
}

// eventCursor reads where to start: Last-Event-ID wins over ?after; both are whole numbers.
func eventCursor(r *http.Request) (int64, error) {
	v := r.Header.Get("Last-Event-ID")
	if v == "" {
		v = r.URL.Query().Get("after")
	}
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, stErr(http.StatusBadRequest, ReasonBadRequest, "Last-Event-ID and after must be a whole number")
	}
	return n, nil
}

// streamDeadline is when an event stream must end: the first of the agentøkt's expiry and idle expiry,
// the caller's verified token exp, and sseAccessInterval from now.
func streamDeadline(c caller, sess sessionRow) time.Time {
	d := time.Now().Add(sseAccessInterval)
	for _, t := range []time.Time{sess.Expires, sess.IdleExpires, c.TokenExp} {
		if t.Before(d) {
			d = t
		}
	}
	return d
}

// streamStillReadable checks access again during a stream: binding, team membership now, visibility.
func (s *server) streamStillReadable(ctx context.Context, db *DB, c caller, sess sessionRow) bool {
	if c.teamsNow == nil {
		return false
	}
	teams, err := c.teamsNow(ctx)
	if err != nil {
		return false
	}
	c.Teams = teams
	now, err := s.readableSession(ctx, db, c, sess.NS, sess.Name, false)
	return err == nil && now.UID == sess.UID && now.contentFor(c)
}

// sessionEvents serves the event stream: SSE with Accept: text/event-stream, else a JSON page.
// Events are content: only content readers, 404 for anyone else.
func (s *server) sessionEvents(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, ns, name := r.Context(), r.PathValue("namespace"), r.PathValue("name")
	sess, err := s.readableSession(ctx, db, c, ns, name, false)
	if err != nil {
		return err
	}
	if !sess.contentFor(c) {
		return errV1NotFound
	}
	after, err := eventCursor(r)
	if err != nil {
		return err
	}
	if err = db.eventKept(ctx, sess, after); err != nil {
		return err
	}
	if err = db.auditContentRead(ctx, c, sess, "events"); err != nil {
		return err
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		limit, cur, pageErr := parsePage(r)
		switch {
		case pageErr != nil:
			return pageErr
		case cur.Name != "" || cur.Namespace != "":
			return stErr(http.StatusBadRequest, ReasonBadRequest, "invalid continue")
		case cur.ID > 0:
			if err = db.eventKept(ctx, sess, cur.ID); err != nil {
				return err
			}
			after = max(after, cur.ID)
		}
		events, evErr := db.eventsAfter(ctx, sess, after, limit+1)
		if evErr != nil {
			return evErr
		}
		writeList(w, "AgentSessionEventList", events[:min(len(events), limit)], len(events) > limit, func(e SessionEvent) serverCursor { return serverCursor{ID: e.id} })
		return nil
	}
	if c.TokenExp.IsZero() {
		return stErr(http.StatusUnauthorized, ReasonPersonTokenRequired, "the token has no exp")
	}
	rc := http.NewResponseController(w)
	// Headers before the first flush: a flush commits them.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err = rc.Flush(); err != nil {
		return nil
	}
	// The stream ends at the first of the agentøkt's expiry, the caller's token expiry and the access interval.
	// The client reconnects with Last-Event-ID, and that request rechecks token, binding, membership and visibility.
	ctx, cancel := context.WithDeadline(ctx, streamDeadline(c, sess))
	defer cancel()
	poll, keepAlive, recheck := time.NewTicker(ssePoll), time.NewTicker(sseKeepAlive), time.NewTicker(sseRecheck)
	defer poll.Stop()
	defer keepAlive.Stop()
	defer recheck.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		events, err := db.eventsAfter(ctx, sess, after, eventPageSize)
		if err != nil {
			return nil // headers are sent; the client reconnects with Last-Event-ID
		}
		for _, e := range events {
			if ctx.Err() != nil {
				return nil
			}
			raw, _ := json.Marshal(e)
			// No event: line: the type is in the JSON envelope, so nothing stored is written outside JSON.
			if _, err = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.id, raw); err != nil { //nolint:gosec // text/event-stream of JSON, not HTML
				return nil
			}
			after = e.id
			if e.Type == "session.closed" {
				_ = rc.Flush()
				return nil
			}
		}
		_ = rc.Flush()
		if len(events) == eventPageSize {
			// A long replay still rechecks access when it is due.
			select {
			case <-recheck.C:
				if !s.streamStillReadable(ctx, db, c, sess) {
					return nil
				}
			default:
			}
			continue
		}
		if len(events) == 0 {
			// Caught up on a closed agentøkt (also one reconnecting after session.closed): nothing more comes.
			now, nowErr := db.sessionByName(ctx, ns, name, false)
			// Closed, and every event up to session.closed read: a close that commits after the empty read
			// above still gets its session.closed delivered on the next pass.
			if nowErr != nil || now.UID != sess.UID || (now.ClosedAt != nil && after >= now.LastEventID) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-keepAlive.C:
			if ctx.Err() != nil {
				return nil
			}
			if _, err = fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return nil
			}
		case <-recheck.C:
			if !s.streamStillReadable(ctx, db, c, sess) {
				return nil
			}
		case <-poll.C:
		}
	}
}

// InputRequest is one input request (part 14.1). Arguments and the target (server, route) are content:
// a metadata reader gets neither, only the rest with argumentsHash (part 14.9, 14.11).
type InputRequest struct {
	ID                string          `json:"id"`
	State             string          `json:"state"`
	Run               string          `json:"run"`
	Server            string          `json:"server,omitempty"`
	Route             string          `json:"route,omitempty"`
	Tool              string          `json:"tool"`
	Arguments         json.RawMessage `json:"arguments,omitempty"`
	ArgumentsHash     string          `json:"argumentsHash"`
	ApproverPolicy    string          `json:"approverPolicy"`
	ProfileGeneration int64           `json:"profileGeneration"`
	CreatedAt         time.Time       `json:"createdAt"`
}

// listInputRequests serves list and, with {id}, get (part 14.1). Content readers see every request in full;
// under ApproverOnly a team member who may approve sees the pending ones in full (part 14.11). Every other
// metadata reader, and /fleet on a Delegated agentøkt, gets metadata and argumentsHash (part 14.9).
// Content reads are audited; a caller who may not see the agentøkt gets 404.
func (s *server) listInputRequests(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, id, state := r.Context(), r.PathValue("id"), r.URL.Query().Get("state")
	if id != "" && !uuidRegex.MatchString(id) {
		return errV1NotFound
	}
	if !slices.Contains([]string{"", "Pending", "Approved", "Rejected", "Used", "Expired"}, state) {
		return invalid("state", "must be Pending, Approved, Rejected, Used or Expired")
	}
	sess, err := s.readableSession(ctx, db, c, r.PathValue("namespace"), r.PathValue("name"), false)
	if err != nil {
		return err
	}
	// /fleet never shows the arguments of a Delegated agentøkt (part 14.11), even to its person.
	content := sess.contentFor(c) && (!sess.delegated() || c.ClientID != "")
	approverOnly := !content && !sess.delegated() && sess.Visibility == VisibilityApproverOnly && c.in(sess.NS) && sess.notStarter(c)
	rows, err := db.pool.Query(ctx, `SELECT id::text, state, run_uid::text, server, route, tool, arguments, arguments_hash, approver_policy, profile_generation, created_at
		FROM agent_input_requests WHERE session_uid = $1
		AND ($2 = '' OR id = NULLIF($2, '')::uuid) AND ($3 = '' OR state = $3) ORDER BY created_at, id`, sess.UID, id, state)
	if err != nil {
		return err
	}
	shown := false
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (InputRequest, error) {
		var i InputRequest
		var args string
		scanErr := row.Scan(&i.ID, &i.State, &i.Run, &i.Server, &i.Route, &i.Tool, &args, &i.ArgumentsHash, &i.ApproverPolicy, &i.ProfileGeneration, &i.CreatedAt)
		if content || (approverOnly && i.State == "Pending" && i.ApproverPolicy == "ProfileTeam") {
			i.Arguments, shown = json.RawMessage(args), true
		} else {
			i.Server, i.Route = "", ""
		}
		return i, scanErr
	})
	if err != nil {
		return err
	}
	if id != "" && len(items) == 0 {
		return errV1NotFound
	}
	if shown {
		if err = db.auditContentRead(ctx, c, sess, cmp.Or(map[bool]string{true: "inputrequest " + id}[id != ""], "inputrequests")); err != nil {
			return err
		}
	}
	if id != "" {
		writeObject(w, http.StatusOK, items[0])
		return nil
	}
	writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": "InputRequestList", "items": emptyIfNil(items)})
	return nil
}

// runName is a kjøring's name in the API: <agentøkt>-r<n> (part 1), as the answer to messages and decision gives it.
func runName(session string, n int) string { return fmt.Sprintf("%s-r%d", session, n) }

// sessionRuns serves runs list and, with {run}, get: metadata of each kjøring, for every metadata reader
// of the agentøkt (part 1). Reading only; runs are created by fleet-control, never by a client.
func (s *server) sessionRuns(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, one := r.Context(), r.PathValue("run")
	sess, err := s.readableSession(ctx, db, c, r.PathValue("namespace"), r.PathValue("name"), false)
	if err != nil {
		return err
	}
	q, args := `WHERE session_uid = $1 ORDER BY n`, []any{sess.UID}
	if one != "" {
		// Only the canonical name <agentøkt>-r<n> with n in INT range, read through UNIQUE (session_uid, n).
		digits, ok := strings.CutPrefix(one, sess.Name+"-r")
		n, perr := strconv.ParseInt(digits, 10, 32)
		if !ok || perr != nil || n <= 0 || runName(sess.Name, int(n)) != one {
			return errV1NotFound
		}
		q, args = `WHERE session_uid = $1 AND n = $2`, append(args, n)
	}
	rows, err := db.pool.Query(ctx, `SELECT uid::text, n, trigger, COALESCE(input_request::text, ''), profile_generation, deadline, state, COALESCE(reason, ''),
		started_at, finished_at, `+runBudgetUsed+`, stopped_by::text, mcp_until, COALESCE(mcp_reason, ''), created_at
		FROM agent_runs r `+q, args...)
	// shortcut: the list has no limit/continue (an agentøkt has few kjøringer); page it when runs per agentøkt grow.
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AgentRun, error) {
		var a AgentRun
		var n int
		var state, reason string
		var stoppedBy *string
		var used int64
		var created time.Time
		scanErr := row.Scan(&a.Metadata.UID, &n, &a.Spec.Trigger, &a.Spec.InputRequest, &a.Spec.ProfileGeneration, &a.Spec.Deadline, &state, &reason,
			&a.Status.StartedAt, &a.Status.FinishedAt, &used, &stoppedBy, &a.Status.Mcp.Until, &a.Status.Mcp.Reason, &created)
		if scanErr != nil {
			return a, scanErr
		}
		// The run's message (from the worker) is left out: metadata readers see runs too.
		a.APIVersion, a.Kind, a.Status.BudgetUsedUSD = apiGroupVersion, "AgentRun", float64(used)/1e6
		a.Metadata.Name, a.Metadata.Namespace, a.Metadata.CreationTimestamp = runName(sess.Name, n), sess.NS, &created
		at := created
		switch {
		case a.Status.FinishedAt != nil:
			at = *a.Status.FinishedAt
		case a.Status.StartedAt != nil:
			at = *a.Status.StartedAt
		}
		a.Status.Conditions = []Condition{{Type: state, Status: "True", Reason: cmp.Or(reason, state), ObservedGeneration: 1, LastTransitionTime: at}}
		if a.Status.FinishedAt != nil {
			// The outcome is the reason it ended (Completed, AwaitingInput, HarnessError ...), the condition its state.
			a.Status.Outcome = cmp.Or(reason, state)
		}
		if stoppedBy != nil {
			a.Status.StoppedBy = storedActor(ctx, *stoppedBy)
		}
		return a, nil
	})
	if err != nil {
		return err
	}
	if one == "" {
		writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": "AgentRunList", "items": emptyIfNil(items)})
		return nil
	}
	if len(items) == 0 {
		return errV1NotFound
	}
	writeObject(w, http.StatusOK, items[0])
	return nil
}
