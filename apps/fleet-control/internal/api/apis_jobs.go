//lint:file-ignore U1000 shortcut: interim during #3812 lanes (b)-(d) and PR2, which use or delete these.
package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// AgentJob on v1alpha1 (#2748 PR 3a). A job is ordered by a person in the
// team through my-copilot, or by a person through an app (delegated, OBO).
// The orderer is (orderer_client_id, orderer_subject): ('', '') for a person
// via my-copilot, (azp, oid) for a delegated job. Names are unique per
// orderer, and a caller only ever sees its own orderer's jobs. The person
// behind every job, (team, azp, oid), is recorded from the token for audit
// (#3646): created_by_client_id and created_by_oid.

// ProfileRef names an agent profile.
type ProfileRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// AgentJobSpec is the spec of an AgentJob resource.
type AgentJobSpec struct {
	Type         string          `json:"type"`
	Params       json.RawMessage `json:"params,omitempty"`
	OnExpiry     string          `json:"onExpiry,omitempty"`
	MaxAttempts  int             `json:"maxAttempts,omitempty"`
	AgentProfile *ProfileRef     `json:"agentProfile,omitempty"`
}

// BoundProfile names the profile generation a job runs under.
type BoundProfile struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int    `json:"generation"`
}

// AgentJobStatus is the status of an AgentJob resource.
type AgentJobStatus struct {
	Conditions     []Condition     `json:"conditions"`
	Attempts       int             `json:"attempts"`
	StartTime      *time.Time      `json:"startTime,omitempty"`
	CompletionTime *time.Time      `json:"completionTime,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	// CreatedBy is the person by display name and team, with the token's azp as clientID.
	// Absent for a job without a recorded person (#3646, #3717). Never carries an ident or oid.
	CreatedBy *Actor `json:"createdBy,omitempty"`
	// Orderer is the app for a delegated job; absent for a person via my-copilot.
	Orderer      *Actor        `json:"orderer,omitempty"`
	AgentProfile *BoundProfile `json:"agentProfile,omitempty"`
	// Mcp is the person's MCP access for the job (#3744); absent when none was set up.
	Mcp *McpStatus `json:"mcp,omitempty"`
	// StoppedBy is who cancelled or killed the job; System for fleet-control itself. Absent on
	// jobs stopped before it was recorded. Never carries an ident or oid.
	StoppedBy *Actor `json:"stoppedBy,omitempty"`
}

// AgentJob is the AgentJob resource.
type AgentJob struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Metadata   ObjectMeta     `json:"metadata"`
	Spec       AgentJobSpec   `json:"spec"`
	Status     AgentJobStatus `json:"status"`
}

// TerminationRequest is POST .../agentjobs/{name}/termination.
type TerminationRequest struct {
	Mode   string `json:"mode"`
	Reason string `json:"reason,omitempty"`
}

// Names of jobs created before v1alpha1; a client may not choose one.
var legacyJobName = regexp.MustCompile(`^job-[0-9]+$`)

// boundProfile is a published, live agent profile.
type boundProfile struct {
	BoundProfile
	write     bool // some grant allows more than Read
	Principal string
}

// orderableProfileSQL selects a published, live profile generation.
const orderableProfileSQL = `SELECT r.namespace, r.name, g.generation, g.spec::text
	FROM agent_profile_resources r
	JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
	WHERE NOT r.revoked AND g.revoked_at IS NULL AND NOT g.blocked AND g.approved_at IS NOT NULL
	  AND g.expires_at > now() AND `

// profileGrantsLiveSQL requires every grant on generation g (at least one) to
// have an unrevoked agent_profile_grants row matching g.grant_hashes, a
// published MCP server with a live published version, and no server version
// revoked at or after the grant. Rows with empty, missing or malformed
// grant_hashes or spec.grants fail closed.
const profileGrantsLiveSQL = `(
	jsonb_typeof(g.grant_hashes) = 'object'
	AND EXISTS (SELECT 1 FROM jsonb_object_keys(CASE WHEN jsonb_typeof(g.grant_hashes) = 'object' THEN g.grant_hashes ELSE '{}'::jsonb END))
	AND jsonb_typeof(g.spec->'grants') = 'array'
	AND jsonb_array_length(CASE WHEN jsonb_typeof(g.spec->'grants') = 'array' THEN g.spec->'grants' ELSE '[]'::jsonb END) > 0
	AND NOT EXISTS (
		SELECT 1
		FROM jsonb_array_elements(CASE WHEN jsonb_typeof(g.spec->'grants') = 'array' THEN g.spec->'grants' ELSE '[]'::jsonb END) gr
		WHERE COALESCE(gr->'serverRef'->>'namespace', '') = ''
		   OR COALESCE(gr->'serverRef'->>'name', '') = ''
		   OR NOT ((CASE WHEN jsonb_typeof(g.grant_hashes) = 'object' THEN g.grant_hashes ELSE '{}'::jsonb END) ? ((gr->'serverRef'->>'namespace') || '/' || (gr->'serverRef'->>'name')))
	)
	AND NOT EXISTS (
		SELECT 1
		FROM jsonb_object_keys(CASE WHEN jsonb_typeof(g.grant_hashes) = 'object' THEN g.grant_hashes ELSE '{}'::jsonb END) k
		WHERE NOT EXISTS (
			SELECT 1
			FROM agent_profile_grants a
			JOIN servers s
			  ON s.namespace = split_part(k, '/', 1)
			 AND s.name = split_part(k, '/', 2)
			 AND k = s.namespace || '/' || s.name
			JOIN server_versions pv
			  ON pv.namespace = s.namespace
			 AND pv.name = s.name
			 AND pv.version = s.published_version
			WHERE a.namespace = g.namespace
			  AND a.name = g.name
			  AND a.generation = g.generation
			  AND a.server = k
			  AND a.revoked_at IS NULL
			  AND NULLIF(g.grant_hashes->>k, '') IS NOT NULL
			  AND a.content_hash = g.grant_hashes->>k
			  AND s.status = 'published'
			  AND pv.route_path IS NOT NULL
			  AND pv.revoked_at IS NULL
			  AND NOT pv.blocked
			  AND NOT EXISTS (
				SELECT 1
				FROM server_versions v
				WHERE v.namespace = s.namespace
				  AND v.name = s.name
				  AND v.revoked_at >= a.granted_at
			  )
		)
	)
)`

func scanLiveProfile(row pgx.Row) (*boundProfile, error) {
	var p boundProfile
	var raw string
	if err := row.Scan(&p.Namespace, &p.Name, &p.Generation, &raw); err != nil {
		return nil, err
	}
	var spec AgentProfileSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return nil, err
	}
	p.Principal = spec.Principal
	for _, g := range spec.Grants {
		// Ranked read < propose < write; anything above read, unknown included, is write.
		p.write = p.write || riskRank[strings.ToLower(g.MaxRisk)] != riskRank["read"]
	}
	return &p, nil
}

// boundBinding is the live WorkloadBinding an app's token resolves to.
type boundBinding struct {
	NS, Name, UID string
	Gen           int
	Profile       string
	ClientID      string
	Cluster, App  string
}

// liveBindingSQL finds the live workload for a client id ($1) and its
// published, unrevoked binding. The live index allows one row per client id.
const liveBindingSQL = `SELECT r.namespace, r.name, r.uid::text, r.published_generation, g.spec->'profileRef'->>'name', w.client_id::text, w.cluster, w.app
	FROM workload_binding_workloads w
	JOIN workload_binding_resources r ON r.namespace = w.namespace AND r.name = w.name AND r.published_generation = w.generation
	JOIN workload_binding_generations g ON g.namespace = w.namespace AND g.name = w.name AND g.generation = w.generation
	WHERE w.live AND NOT r.revoked AND g.revoked_at IS NULL AND w.client_id = $1::uuid AND w.principal = 'Delegated' AND NOT ` + bindingStaleSQL

// bindingStaleSQL: the binding generation g was approved before its profile last changed type (F154).
const bindingStaleSQL = `EXISTS (SELECT 1 FROM agent_profile_resources spr WHERE spr.namespace = g.namespace
	AND spr.name = g.spec->'profileRef'->>'name' AND spr.principal_changed_at IS NOT NULL AND (g.approved_at IS NULL OR g.approved_at <= spr.principal_changed_at))`

// jobScope checks that c may use agent jobs in ns. A person must be a
// member (404 otherwise). A delegated app must be a workload in a live
// WorkloadBinding (401 otherwise), and that binding must be in ns (404).
// The person behind a delegated token must still be a member of ns (403,
// F148), so one who left the team neither orders, reads nor stops jobs.
// The returned binding is the app's, nil for a person.
func jobScope(ctx context.Context, db *DB, c caller, ns string) (*boundBinding, error) {
	if c.ClientID == "" {
		return nil, memberOf(c, ns)
	}
	if !uuidRegex.MatchString(c.ClientID) {
		return nil, stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not a workload in a workload binding")
	}
	var b boundBinding
	err := db.pool.QueryRow(ctx, liveBindingSQL, c.ClientID).Scan(&b.NS, &b.Name, &b.UID, &b.Gen, &b.Profile, &b.ClientID, &b.Cluster, &b.App)
	if errors.Is(err, pgx.ErrNoRows) {
		// A person's token through an app bound only for «På vegne av team».
		var other bool
		if qErr := db.pool.QueryRow(ctx, `SELECT EXISTS (`+strings.Replace(liveBindingSQL, "w.principal = 'Delegated'", "w.principal <> 'Delegated'", 1)+`)`, c.ClientID).Scan(&other); qErr != nil {
			return nil, qErr
		}
		if other {
			return nil, errPrincipalMismatch
		}
		return nil, stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not a workload in a workload binding")
	}
	if err != nil {
		return nil, err
	}
	if b.NS != ns {
		return nil, errV1NotFound
	}
	if !c.in(b.NS) {
		return nil, stErr(http.StatusForbidden, ReasonNotTeamMember, "Du er ikke medlem av team %s. Bare medlemmer av teamet kan bruke agentjobber gjennom appen.", b.NS)
	}
	return &b, nil
}

var errPrincipalMismatch = stErr(http.StatusForbidden, ReasonPrincipalMismatch, "Agentprofilen er «På vegne av team» og tar ikke imot bestillinger på vegne av en person.")

// publishedPrincipal is the principal of the profile's published generation, "" if none.
func publishedPrincipal(ctx context.Context, q store.Querier, ns, name string) (string, error) {
	var principal string
	err := q.QueryRow(ctx, `SELECT COALESCE((SELECT g.spec->>'principal' FROM agent_profile_resources r JOIN agent_profile_generations g
		ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
		WHERE r.namespace = $1 AND r.name = $2 AND NOT r.revoked), '')`, ns, name).Scan(&principal)
	return principal, err
}

// appClientID resolves an agent app's client id on every call (00 del 9 S6).
// No entry is 403 AppNotPreAuthorized; any other failure is 503.
func (s *server) appClientID(cluster, ns, app string) (string, error) {
	id, err := s.resolveClientID(cluster, ns, app)
	switch {
	case errors.Is(err, auth.ErrNotPreAuthorized):
		return "", stErr(http.StatusForbidden, ReasonAppNotPreAuthorized, "%s:%s:%s is not pre-authorized: add it to fleet-control's accessPolicy.inbound", cluster, ns, app)
	case err != nil:
		// The names come from the request; strip line breaks before logging.
		slog.Warn("agent identity lookup failed", "err", strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\n", ""), "\r", ""))
		return "", stErr(http.StatusServiceUnavailable, ReasonIdentityLookupFailed, "the app's client id cannot be looked up")
	}
	return id, nil
}

func hasReason(err error, reason string) bool {
	st, ok := errors.AsType[*statusError](err)
	return ok && st.reason == reason
}

// orderHook runs between an order's checks and its transaction; tests only.
var orderHook = func() {}

// ordererKey is (orderer_client_id, orderer_subject) for c.
func ordererKey(c caller) (string, string) {
	if c.ClientID == "" {
		return "", ""
	}
	return c.ClientID, c.Oid
}

const jobCols = `j.id, j.name, j.kind, j.params::text, j.state, j.on_expiry, j.attempts, j.max_attempts, j.result::text,
	j.created_by, j.created_by_kind, COALESCE(j.created_by_client_id, ''), j.created_by_oid IS NOT NULL AND j.created_by_kind IS NOT NULL, j.orderer_client_id, j.submitted_spec::text, j.agent_profile_generation,
	j.resource_version, j.created_at, j.updated_at, (SELECT min(l.created_at) FROM runtime_leases l WHERE l.job_id = j.id), j.mcp_until, j.mcp_reason, EXISTS (SELECT 1 FROM runtime_orderer_tokens t WHERE t.job_id = j.id),
	j.stop, (SELECT n.name FROM person_names n WHERE j.stop->>'kind' = 'User' AND n.ident = j.stop->>'by'),
	(SELECT n.name FROM person_names n WHERE n.ident = j.created_by)`

// jobWhere selects the caller's own jobs in a team: $1 team, $2 client, $3 subject.
const jobWhere = ` FROM runtime_jobs j WHERE j.team = $1 AND j.orderer_client_id = $2 AND j.orderer_subject = $3`

// teamJobs is the jobs c sees in team $1: a person in /fleet sees every job in the team, an app's
// included, since the team answers for them (#3707); a delegated app only its own (jobWhere, $2, $3).
func teamJobs(c caller) string {
	if c.ClientID == "" {
		return ` FROM runtime_jobs j WHERE j.team = $1 AND $2 = '' AND $3 = ''`
	}
	return jobWhere
}

// jobID finds the job c names in ns. Names are unique per orderer, so in /fleet a name can match an app's
// jobs too: the person's own job wins, then a single app job; several app jobs and none of the person's own
// is 409, never a guess. job-<id> names any one job.
func jobID(ctx context.Context, db *DB, c caller, ns, name string) (int64, error) {
	client, subject := ordererKey(c)
	if c.ClientID != "" {
		var id int64
		err := db.pool.QueryRow(ctx, `SELECT j.id`+jobWhere+byName, ns, client, subject, name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, errV1NotFound
		}
		return id, err
	}
	rows, err := db.pool.Query(ctx, `SELECT j.id, j.orderer_client_id = '' FROM runtime_jobs j WHERE j.team = $1
		AND (j.name = $2 OR 'job-' || j.id = $2) ORDER BY j.orderer_client_id <> '', j.id LIMIT 2`, ns, name)
	if err != nil {
		return 0, err
	}
	type hit struct {
		id  int64
		own bool
	}
	hits, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (hit, error) {
		var h hit
		return h, r.Scan(&h.id, &h.own)
	})
	switch {
	case err != nil:
		return 0, err
	case len(hits) == 0:
		return 0, errV1NotFound
	case len(hits) == 2 && !hits[0].own:
		return 0, conflict("metadata.name", ReasonJobNameAmbiguous, "several jobs ordered through apps in team %s are named %s; use the job's metadata.uid instead", ns, name)
	}
	return hits[0].id, nil
}

// byName matches a job by name or by metadata.uid (job-<id>, which no new name may take): $4.
const byName = ` AND (j.name = $4 OR 'job-' || j.id = $4)`

func scanJob(row pgx.Row, ns string) (int64, AgentJob, error) {
	var (
		id                    int64
		name, result, spec    *string
		kind, params, state   string
		onExpiry, by          string
		byKind                *string
		byAzp                 string
		byKnown               bool
		attempts, maxAttempts int
		client                string
		profileGen            *int
		rv                    int64
		created, updated      time.Time
		started, mcpUntil     *time.Time
		mcpReason             *string
		mcpStored             bool
		stop                  *jobStop
		stopName, byName      *string
	)
	err := row.Scan(&id, &name, &kind, &params, &state, &onExpiry, &attempts, &maxAttempts, &result, &by, &byKind, &byAzp, &byKnown, &client, &spec, &profileGen, &rv, &created, &updated, &started, &mcpUntil, &mcpReason, &mcpStored, &stop, &stopName, &byName)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, AgentJob{}, errV1NotFound
	}
	if err != nil {
		return 0, AgentJob{}, err
	}
	j := AgentJob{APIVersion: apiGroupVersion, Kind: "AgentJob"}
	j.Metadata = ObjectMeta{Name: "job-" + strconv.FormatInt(id, 10), UID: "job-" + strconv.FormatInt(id, 10), Namespace: ns, ResourceVersion: strconv.FormatInt(rv, 10), Generation: 1, CreationTimestamp: &created}
	if name != nil {
		j.Metadata.Name = *name
	}
	if spec != nil {
		if err := json.Unmarshal([]byte(*spec), &j.Spec); err != nil {
			return 0, j, err
		}
	} else {
		// Created before submitted_spec existed: the spec follows from the columns.
		j.Spec = AgentJobSpec{Type: kind, Params: json.RawMessage(params), OnExpiry: upperFirst(onExpiry), MaxAttempts: maxAttempts}
	}
	st := &j.Status
	st.Attempts, st.StartTime = attempts, started
	if byKnown {
		st.CreatedBy = jobStop{Kind: *byKind, By: by, Client: byAzp}.actor(ns, byName)
	}
	if client != "" {
		st.Orderer = &Actor{Kind: "Application", Name: client, ClientID: client, Team: ns}
	}
	if profileGen != nil && j.Spec.AgentProfile != nil {
		st.AgentProfile = &BoundProfile{Namespace: j.Spec.AgentProfile.Namespace, Name: j.Spec.AgentProfile.Name, Generation: *profileGen}
	}
	st.Mcp = mcpStatus(mcpUntil, mcpReason, attempts, mcpStored, time.Now())
	if result != nil {
		st.Result = json.RawMessage(*result)
	}
	reason := upperFirst(state)
	done := state == "succeeded" || state == "failed" || state == "cancelled" || state == "killed"
	if done {
		st.CompletionTime = &updated
	}
	// A cancelled job has no condition of its own: Failed with reason Cancelled.
	st.Conditions = []Condition{
		cond("Queued", state == "queued", reason, 1, updated),
		cond("Running", state == "leased", reason, 1, updated),
		cond("Succeeded", state == "succeeded", reason, 1, updated),
		cond("Failed", state == "failed" || state == "cancelled", reason, 1, updated),
		cond("Killed", state == "killed", reason, 1, updated),
	}
	// A stopped job's true condition says why; a row from before the stop was recorded keeps the state name.
	if done && state != "succeeded" && stop != nil && stop.Cause != "" {
		c := &st.Conditions[3]
		if state == "killed" {
			c = &st.Conditions[4]
		}
		c.Reason, c.Message = stop.Cause, stop.Message
		st.StoppedBy = stop.actor(ns, stopName)
	}
	return id, j, nil
}

// jobStop is runtime_jobs.stop. By is the person's ident or the app and is never sent.
type jobStop struct {
	Cause   string `json:"cause"`
	Kind    string `json:"kind"`
	By      string `json:"by"`
	Client  string `json:"client"`
	Message string `json:"message"`
}

// actor is who stopped the job in team ns: a person by name and team, an app by client id, or fleet-control.
func (s jobStop) actor(ns string, name *string) *Actor {
	switch s.Kind {
	case "System":
		return &Actor{Kind: "System", Name: "fleet-control"}
	case "Application":
		return &Actor{Kind: "Application", Name: cmp.Or(s.Client, s.By), ClientID: cmp.Or(s.Client, s.By), Team: ns}
	case "User":
		a := &Actor{Kind: "User", ClientID: s.Client, Team: ns}
		if name != nil {
			a.DisplayName = *name
		}
		return a
	}
	return nil
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// jobReadScope is jobScope for reading jobs: a delegated app reads nothing
// once its binding's profile is revoked, blocked or expired. A revoked grant
// alone keeps reads open, so the app can see why its jobs stopped.
func jobReadScope(ctx context.Context, db *DB, c caller, ns string) error {
	b, err := jobScope(ctx, db, c, ns)
	if err != nil || b == nil {
		return err
	}
	var ok bool
	err = db.pool.QueryRow(ctx, `SELECT EXISTS (`+orderableProfileSQL+`r.namespace = $1 AND r.name = $2)`, b.NS, b.Profile).Scan(&ok)
	if err == nil && !ok {
		return errV1NotFound
	}
	return err
}

func listJobsV1(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := jobReadScope(r.Context(), db, c, ns); err != nil {
		return err
	}
	client, subject := ordererKey(c)
	rows, err := db.pool.Query(r.Context(), `SELECT `+jobCols+teamJobs(c)+` ORDER BY j.id`, ns, client, subject)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AgentJob, error) {
		_, j, scanErr := scanJob(row, ns)
		return j, scanErr
	})
	if err != nil {
		return err
	}
	writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": "AgentJobList", "items": emptyIfNil(items)})
	return nil
}

func getJobV1(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if err := jobReadScope(r.Context(), db, c, ns); err != nil {
		return err
	}
	id, err := jobID(r.Context(), db, c, ns, r.PathValue("name"))
	if err != nil {
		return err
	}
	_, j, err := scanJob(db.pool.QueryRow(r.Context(), `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), ns)
	if err == nil {
		writeObject(w, http.StatusOK, j)
	}
	return err
}

// canonJobSpec validates spec and fills in the defaults, so a retry that
// writes a default out gives the same job.
func canonJobSpec(spec AgentJobSpec, p *boundProfile) (AgentJobSpec, error) {
	if !dnsLabelRegex.MatchString(spec.Type) {
		return spec, invalid("spec.type", "must be a lowercase DNS label")
	}
	if len(spec.Params) == 0 || string(spec.Params) == "null" {
		spec.Params = json.RawMessage("{}")
	}
	var obj map[string]any
	if len(spec.Params) > maxParams || json.Unmarshal(spec.Params, &obj) != nil || obj == nil {
		return spec, invalid("spec.params", "must be a JSON object of at most %d bytes", maxParams)
	}
	switch spec.OnExpiry {
	case "":
		spec.OnExpiry = "Requeue"
	case "Requeue", "Fail":
	default:
		return spec, invalid("spec.onExpiry", "must be Requeue or Fail")
	}
	pol, ok := principalDefaults[p.Principal]
	if !ok {
		return spec, errPrincipalMismatch
	}
	switch {
	case pol.MaxAttempts > 0 && spec.MaxAttempts == 0:
		spec.MaxAttempts = pol.MaxAttempts
	case pol.MaxAttempts > 0 && spec.MaxAttempts > pol.MaxAttempts:
		return spec, invalid("spec.maxAttempts", "must be at most %d for principal %s", pol.MaxAttempts, p.Principal)
	case spec.MaxAttempts == 0 && p.write:
		spec.MaxAttempts = 1
	case spec.MaxAttempts == 0:
		spec.MaxAttempts = 3
	case spec.MaxAttempts < 1 || spec.MaxAttempts > 10:
		return spec, invalid("spec.maxAttempts", "must be 1 to 10")
	case spec.MaxAttempts > 1 && p.write:
		return spec, invalid("spec.maxAttempts", "must be 1 for a profile that may write")
	}
	spec.AgentProfile = &ProfileRef{Namespace: p.Namespace, Name: p.Name}
	return spec, nil
}

func (s *server) createJobV1(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, ns := r.Context(), r.PathValue("namespace")
	b, err := jobScope(ctx, db, c, ns)
	if err != nil {
		return err
	}
	in, err := decodeResource[AgentJobSpec](w, r, "AgentJob", ns, "")
	if err != nil {
		return err
	}
	name := in.Metadata.Name
	if legacyJobName.MatchString(name) {
		return invalid("metadata.name", "job-<number> is reserved for jobs created before v1alpha1")
	}
	if len(in.Metadata.Labels) > 0 || len(in.Metadata.Annotations) > 0 {
		return invalid("metadata", "labels and annotations are not supported on AgentJob")
	}
	ref := in.Spec.AgentProfile
	switch {
	case b != nil && ref != nil && (ref.Namespace != b.NS || ref.Name != b.Profile):
		return invalid("spec.agentProfile", "must be the agent profile of the ordering app's workload binding, %s/%s", b.NS, b.Profile)
	case b != nil:
		ref = &ProfileRef{Namespace: b.NS, Name: b.Profile}
	case ref == nil:
		return invalid("spec.agentProfile", "is required")
	case ref.Namespace != ns:
		return invalid("spec.agentProfile", "must be a profile in %s", ns)
	}
	// Every order today is a person's (F154): a «På vegne av team» profile is 403, not 404.
	principal, err := publishedPrincipal(ctx, db.pool, ref.Namespace, ref.Name)
	if err != nil {
		return err
	}
	if principal != "" && principal != PrincipalDelegated {
		return errPrincipalMismatch
	}
	p, err := scanLiveProfile(db.pool.QueryRow(ctx, orderableProfileSQL+profileGrantsLiveSQL+` AND r.namespace = $1 AND r.name = $2`, ref.Namespace, ref.Name))
	switch {
	case errors.Is(err, pgx.ErrNoRows) && b != nil:
		return stErr(http.StatusForbidden, ReasonBindingNotReady, "the agent profile %s/%s of workload binding %s is not published with active grants", b.NS, b.Profile, b.Name)
	case errors.Is(err, pgx.ErrNoRows):
		return invalid("spec.agentProfile", "%s/%s is not a published agent profile with active grants", ref.Namespace, ref.Name)
	case err != nil:
		return err
	}
	// Looked up on every order: an app taken out of accessPolicy.inbound, or
	// recreated with another client id, stops getting jobs (00 del 9 S6).
	if b != nil {
		id, lookupErr := s.appClientID(b.Cluster, b.NS, b.App)
		if lookupErr != nil {
			return lookupErr
		}
		if id != b.ClientID {
			return stErr(http.StatusForbidden, ReasonUnknownClient, "the client id of %s:%s:%s has changed since the workload binding was approved; team %s submits it again", b.Cluster, b.NS, b.App, b.NS)
		}
	}
	spec, err := canonJobSpec(in.Spec, p)
	if err != nil {
		return err
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	client, subject := ordererKey(c)
	// A delegated orderer is stored as {issuer, client, subject}; refuse
	// rather than write a job whose orderer cannot be named (#2896).
	if client != "" && (entraIssuer == "" || subject == "") {
		return stErr(http.StatusServiceUnavailable, ReasonOrdererUnknown, "the orderer's issuer or subject is unknown")
	}
	// Every job records its person from the token, never from the body (#3646).
	if c.Oid == "" || c.Azp == "" {
		return stErr(http.StatusServiceUnavailable, ReasonOrdererUnknown, "the token's oid or azp is unknown")
	}
	// The name check comes before the kill switch: a retry of a job that
	// exists gets it back even while the switch is on.
	existing := func() error {
		var same bool
		id, j, lookupErr := scanJob(db.pool.QueryRow(ctx, `SELECT `+jobCols+jobWhere+byName, ns, client, subject, name), ns)
		if lookupErr != nil {
			return lookupErr
		}
		if cmpErr := db.pool.QueryRow(ctx, `SELECT COALESCE(submitted_spec = $2::jsonb, false) FROM runtime_jobs WHERE id = $1`, id, string(specJSON)).Scan(&same); cmpErr != nil {
			return cmpErr
		}
		if !same {
			return &statusError{code: http.StatusConflict, reason: ReasonAlreadyExists, msg: "a job named " + name + " exists with another spec"}
		}
		writeObject(w, http.StatusOK, j)
		return nil
	}
	if err = existing(); !errors.Is(err, errV1NotFound) {
		return err
	}
	actor := c.actor()
	var bindingUID, workloadClient *string
	var bindingGen *int
	if b != nil {
		bindingUID, bindingGen, workloadClient = &b.UID, &b.Gen, &b.ClientID
	}
	orderHook()
	var id int64
	// Before the insert, so the token never outlives created_at + max runtime.
	orderedAt := time.Now()
	// Only a person via my-copilot: app-ordered jobs get no MCP in the pilot (design part 8).
	mcp := s.orderer != nil && client == "" && principalDefaults[p.Principal].AllowMCP
	// The id is reserved and the token sealed before any lock: KMS latency never holds the kill switch
	// or profile locks. The checks below run under the locks as before.
	var reserved int64
	var token sealedToken
	if mcp {
		if seqErr := db.pool.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('runtime_jobs', 'id'))`).Scan(&reserved); seqErr != nil {
			return seqErr
		}
		token = s.orderer.prepare(ctx, r.Header.Get("Authorization"), reserved, c.Oid, orderedAt.Add(db.maxRuntimeOrDefault()))
	}
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		// In the insert's transaction, after the lock SetKillSwitch takes
		// exclusively: a switch set meanwhile is seen, not raced (#2854).
		if _, lockErr := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); lockErr != nil {
			return lockErr
		}
		var switched bool
		if swErr := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_kill_switches WHERE scope IN ('global', 'team:' || $1))`, ns).Scan(&switched); swErr != nil {
			return swErr
		}
		if switched {
			return stErr(http.StatusServiceUnavailable, ReasonKillSwitchOn, "the kill switch is on for %s", ns)
		}
		// Lifecycle writers lock the resource first; so does the order, so a
		// revocation either commits before the checks below or waits for the job.
		if b != nil {
			if _, lockErr := tx.Exec(ctx, `SELECT 1 FROM workload_binding_resources WHERE namespace = $1 AND name = $2 FOR UPDATE`, b.NS, b.Name); lockErr != nil {
				return lockErr
			}
			var bound bool
			if liveErr := tx.QueryRow(ctx, `SELECT EXISTS (`+liveBindingSQL+` AND r.uid = $2::uuid AND g.spec->'profileRef'->>'name' = $3 AND r.published_generation = $4 AND g.principal = $5)`, b.ClientID, b.UID, b.Profile, b.Gen, p.Principal).Scan(&bound); liveErr != nil {
				return liveErr
			}
			if !bound {
				return stErr(http.StatusForbidden, ReasonBindingNotReady, "workload binding %s no longer binds this app to agent profile %s", b.Name, b.Profile)
			}
		}
		if _, lockErr := tx.Exec(ctx, `SELECT 1 FROM agent_profile_resources WHERE namespace = $1 AND name = $2 FOR UPDATE`, p.Namespace, p.Name); lockErr != nil {
			return lockErr
		}
		var live bool
		if liveErr := tx.QueryRow(ctx, `SELECT EXISTS (`+orderableProfileSQL+profileGrantsLiveSQL+` AND r.namespace = $1 AND r.name = $2 AND g.generation = $3 AND g.spec->>'principal' = $4)`, p.Namespace, p.Name, p.Generation, PrincipalDelegated).Scan(&live); liveErr != nil {
			return liveErr
		}
		if now, prErr := publishedPrincipal(ctx, tx, p.Namespace, p.Name); prErr != nil {
			return prErr
		} else if now != "" && now != PrincipalDelegated {
			return errPrincipalMismatch
		}
		if !live {
			return invalid("spec.agentProfile", "%s/%s is not a published agent profile with active grants", p.Namespace, p.Name)
		}
		insErr := tx.QueryRow(ctx, `INSERT INTO runtime_jobs (id, team, kind, params, on_expiry, max_attempts, created_by, created_by_kind, created_by_client_id, created_by_oid,
				name, submitted_spec, orderer_client_id, orderer_subject, agent_profile_generation, orderer_issuer, orderer_client, orderer_sub,
				workload_binding_uid, workload_binding_generation, workload_client_id, principal)
			VALUES (COALESCE(NULLIF($16::bigint, 0), nextval(pg_get_serial_sequence('runtime_jobs', 'id'))), $1, $2, $3::jsonb, $4, $5, $6, $7, $15, $9::uuid, $10, $11::jsonb, $8, $12, $13,
				CASE WHEN $8 <> '' THEN $14 END, NULLIF($8, ''), CASE WHEN $8 <> '' THEN $12 END, $17::uuid, $18, $19::uuid, $20)
			ON CONFLICT (team, orderer_client_id, orderer_subject, name) WHERE name IS NOT NULL DO NOTHING RETURNING id`,
			ns, spec.Type, string(spec.Params), strings.ToLower(spec.OnExpiry), spec.MaxAttempts, actor.Name, actor.Kind, client, c.Oid,
			name, string(specJSON), subject, p.Generation, entraIssuer, c.Azp, reserved, bindingUID, bindingGen, workloadClient, p.Principal).Scan(&id)
		if insErr != nil {
			return insErr
		}
		if mcp {
			if mcpErr := token.persist(ctx, tx, id, ns); mcpErr != nil {
				return mcpErr
			}
		}
		return jobAudit(ctx, tx, caller{Ident: actor.Name, Kind: actor.Kind, Oid: c.Oid, ClientID: c.Azp}, "job_created", ns, id, map[string]any{"name": name, "type": spec.Type, "orderer": client, "agent_profile": p.Namespace + "/" + p.Name, "generation": p.Generation})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// A twin with the same name won the insert.
		return existing()
	}
	if err != nil {
		return err
	}
	_, j, err := scanJob(db.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), ns)
	if err == nil {
		writeObject(w, http.StatusCreated, j)
	}
	return err
}

func terminateJobV1(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ctx, ns := r.Context(), r.PathValue("namespace")
	if _, err := jobScope(ctx, db, c, ns); err != nil {
		return err
	}
	var req TerminationRequest
	if err := decodeBody(w, r, &req); err != nil {
		return err
	}
	cmd := map[string]string{"Cancel": cmdCancel, "Kill": cmdKill}[req.Mode]
	if cmd == "" || len(req.Reason) > 500 {
		return stErr(http.StatusBadRequest, ReasonBadRequest, "mode must be Cancel or Kill, and reason at most 500 characters")
	}
	id, err := jobID(ctx, db, c, ns, r.PathValue("name"))
	if err != nil {
		return err
	}
	if err = db.SetJobCommand(ctx, caller{Ident: c.Ident, Kind: c.actor().Kind, Oid: c.Oid, ClientID: c.Azp}, ns, id, cmd, req.Reason); err != nil {
		return err
	}
	_, j, err := scanJob(db.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), ns)
	if err == nil {
		writeObject(w, http.StatusOK, j)
	}
	return err
}
