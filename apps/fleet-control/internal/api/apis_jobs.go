package api

import (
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
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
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
	// CreatedBy is the person, with the token's azp as clientID. Kind is
	// Unknown, with no name, for a job without a recorded person (#3646).
	CreatedBy Actor `json:"createdBy"`
	// Orderer is the app for a delegated job; absent for a person via my-copilot.
	Orderer      *Actor        `json:"orderer,omitempty"`
	AgentProfile *BoundProfile `json:"agentProfile,omitempty"`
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
	write    bool // some grant allows more than Read
	identity AgentIdentityV1
	mode     string
}

// orderableProfileSQL is liveProfileSQL without the identity check: a job
// order resolves the identity itself and verifies the generation in the
// insert's transaction (bindIdentity).
const orderableProfileSQL = `SELECT r.namespace, r.name, g.generation, g.spec::text
	FROM agent_profile_resources r
	JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
	WHERE NOT r.revoked AND g.revoked_at IS NULL AND NOT g.blocked AND g.approved_at IS NOT NULL
	  AND g.expires_at > now() AND `

// liveProfileSQL checks the profile and its published generation. Used by
// jobScope so a delegated app can still read and terminate existing jobs
// after a single grant or MCP server is revoked.
const liveProfileSQL = orderableProfileSQL + `g.identity_verified_at IS NOT NULL AND `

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
	p.identity = spec.Identity
	p.mode = spec.Mode
	for _, g := range spec.Grants {
		// Ranked read < propose < write; anything above read, unknown included, is write.
		p.write = p.write || riskRank[strings.ToLower(g.MaxRisk)] != riskRank["read"]
	}
	return &p, nil
}

// jobScope checks that c may use agent jobs in ns. A person must be a
// member (404 otherwise). A delegated app must be the identity of a live
// published profile (401 otherwise), and that profile must be in ns (404).
// The returned profile is the app's, nil for a person.
func jobScope(ctx context.Context, db *DB, c caller, ns string) (*boundProfile, error) {
	if c.ClientID == "" {
		return nil, memberOf(c, ns)
	}
	p, err := scanLiveProfile(db.pool.QueryRow(ctx, liveProfileSQL+modeSQL(c)+`r.published_client_id = $1::uuid AND g.entra_client_id = $1::uuid`, c.ClientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not a published agent profile")
	}
	if err != nil {
		return nil, err
	}
	if p.Namespace != ns {
		return nil, errV1NotFound
	}
	return p, nil
}

// modeSQL narrows a profile query to DelegatedAndApplication for an app's own token (#3707).
func modeSQL(c caller) string {
	if c.Kind == kindApplication {
		return `g.spec->>'mode' = 'DelegatedAndApplication' AND `
	}
	return ""
}

// shortcut: per-app limits are code constants, not per profile; move them to the profile spec when a team needs other numbers.
const (
	appOrdersPerMinute = 10
	appMaxActiveJobs   = 5
)

// takeAppOrder counts one order for an app in the insert's transaction (#3707). The row per azp stays
// locked until commit, so orders from one app on every replica are counted one after the other, and a
// rolled-back order (refused, or a retry of an existing name) costs nothing.
func takeAppOrder(ctx context.Context, tx pgx.Tx, azp string) error {
	var orders, active int
	if err := tx.QueryRow(ctx, `INSERT INTO app_order_limits AS l (azp, window_start, orders) VALUES ($1::uuid, now(), 1)
		ON CONFLICT (azp) DO UPDATE SET
			orders = CASE WHEN l.window_start <= now() - interval '1 minute' THEN 1 ELSE l.orders + 1 END,
			window_start = CASE WHEN l.window_start <= now() - interval '1 minute' THEN now() ELSE l.window_start END
		RETURNING orders`, azp).Scan(&orders); err != nil {
		return err
	}
	if orders > appOrdersPerMinute {
		return stErr(http.StatusTooManyRequests, ReasonRateLimited, "the app may order at most %d jobs per minute", appOrdersPerMinute)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM runtime_jobs WHERE orderer_client_id = $1 AND created_by_kind = 'Application' AND state IN ('queued', 'leased')`, azp).Scan(&active); err != nil {
		return err
	}
	if active >= appMaxActiveJobs {
		return stErr(http.StatusTooManyRequests, ReasonRateLimited, "the app may have at most %d active jobs", appMaxActiveJobs)
	}
	return nil
}

// appClientID resolves an agent app's client id on every call (00 del 9 S6).
// No entry is 403 AppNotPreAuthorized; any other failure is 503.
func (s *server) appClientID(cluster, ns, app string) (string, error) {
	id, err := s.resolveClientID(cluster, ns, app)
	switch {
	case errors.Is(err, auth.ErrNotPreAuthorized):
		return "", stErr(http.StatusForbidden, ReasonAppNotPreAuthorized, "%s:%s:%s is not pre-authorized: add it to fleet-control's accessPolicy.inbound", cluster, ns, app)
	case err != nil:
		// The names come from the profile; strip line breaks before logging.
		slog.Warn("agent identity lookup failed", "err", strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\n", ""), "\r", ""))
		return "", stErr(http.StatusServiceUnavailable, ReasonIdentityLookupFailed, "the app's client id cannot be looked up")
	}
	return id, nil
}

func hasReason(err error, reason string) bool {
	st, ok := errors.AsType[*statusError](err)
	return ok && st.reason == reason
}

// appProfileByLookup finds the one profile in ns whose app resolves to
// clientID, for a delegated app whose id no order has published yet, or
// whose id changed. Two matches are ambiguous and refused.
func (s *server) appProfileByLookup(ctx context.Context, db *DB, c caller, ns string) (*boundProfile, error) {
	clientID := c.ClientID
	rows, err := db.pool.Query(ctx, orderableProfileSQL+`r.namespace = $1 ORDER BY r.name`, ns)
	if err != nil {
		return nil, err
	}
	profiles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*boundProfile, error) { return scanLiveProfile(row) })
	if err != nil {
		return nil, err
	}
	var match *boundProfile
	for _, p := range profiles {
		id, err := s.appClientID(p.identity.Cluster, p.Namespace, p.identity.App)
		if hasReason(err, ReasonAppNotPreAuthorized) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if id != clientID {
			continue
		}
		if match != nil {
			return nil, conflict("spec.identity.app", ReasonClientIDInUse, "the app is the identity of more than one profile in %s", ns)
		}
		match = p
	}
	// Ambiguity is decided over every profile, then an app's own token needs the one match to opt in.
	if match != nil && (c.Kind != kindApplication || match.mode == "DelegatedAndApplication") {
		return match, nil
	}
	return nil, stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not a published agent profile")
}

// bindIdentity verifies generation p with the resolved clientID in the job
// insert's transaction and publishes the id to the gateway. An id that has
// changed replaces the stored one.
func bindIdentity(ctx context.Context, tx pgx.Tx, p *boundProfile, clientID string) error {
	if entraIssuer == "" {
		return stErr(http.StatusServiceUnavailable, ReasonIssuerNotConfigured, "the identity issuer is not configured")
	}
	if err := releaseExpiredClientIDs(ctx, tx, clientID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_profile_generations SET
		identity_verified_at = CASE WHEN entra_client_id = $4::uuid AND identity_verified_at IS NOT NULL THEN identity_verified_at ELSE now() END,
		entra_client_id = $4::uuid, identity_issuer = $5, identity_subject = $4
		WHERE namespace = $1 AND name = $2 AND generation = $3`, p.Namespace, p.Name, p.Generation, clientID, entraIssuer); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET published_client_id = $4::uuid
		WHERE namespace = $1 AND name = $2 AND published_generation = $3 AND NOT revoked AND published_client_id IS DISTINCT FROM $4::uuid`, p.Namespace, p.Name, p.Generation, clientID)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return conflict("spec.identity.app", ReasonClientIDInUse, "the app's client id is in another live profile")
	}
	return err
}

// ordererKey is (orderer_client_id, orderer_subject) for c.
func ordererKey(c caller) (string, string) {
	if c.ClientID == "" {
		return "", ""
	}
	return c.ClientID, c.Oid
}

const jobCols = `j.id, j.name, j.kind, j.params::text, j.state, j.on_expiry, j.attempts, j.max_attempts, j.result::text,
	j.created_by, j.created_by_kind, COALESCE(j.created_by_client_id, ''), j.created_by_oid IS NOT NULL AND j.created_by_kind IS NOT NULL, j.orderer_client_id, j.submitted_spec::text, j.agent_profile_generation,
	j.resource_version, j.created_at, j.updated_at, (SELECT min(l.created_at) FROM runtime_leases l WHERE l.job_id = j.id)`

// jobWhere selects the caller's own jobs in a team: $1 team, $2 client, $3 subject.
const jobWhere = ` FROM runtime_jobs j WHERE j.team = $1 AND j.orderer_client_id = $2 AND j.orderer_subject = $3`

// jobWhereApp selects one app's own jobs (Application) in a team, for a team member who stops one of
// them with ?orderer=<client id> (#3707). $3 is unused and empty, so byName stays $4.
const jobWhereApp = ` FROM runtime_jobs j WHERE j.team = $1 AND j.orderer_client_id = $2 AND j.created_by_kind = 'Application' AND $3::text = ''`

// jobFilter is the caller's own jobs, or with ?orderer the named app's jobs. Only a team member
// (person via my-copilot) may name an app, and only to stop a job (decision on #3707).
func jobFilter(r *http.Request, c caller) (where, client, subject string, err error) {
	app := r.URL.Query().Get("orderer")
	if app != "" && !strings.HasSuffix(r.URL.Path, "/termination") {
		return "", "", "", stErr(http.StatusBadRequest, ReasonBadRequest, "orderer is only accepted on termination")
	}
	if app == "" {
		client, subject = ordererKey(c)
		return jobWhere, client, subject, nil
	}
	if c.ClientID != "" || !uuidRe.MatchString(app) {
		return "", "", "", stErr(http.StatusBadRequest, ReasonBadRequest, "orderer must be an app's client id, and only for a team member")
	}
	return jobWhereApp, app, "", nil
}

// byName matches a job by name, or an unnamed old job by job-<id>: $4.
const byName = ` AND (j.name = $4 OR (j.name IS NULL AND 'job-' || j.id = $4))`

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
		started               *time.Time
	)
	err := row.Scan(&id, &name, &kind, &params, &state, &onExpiry, &attempts, &maxAttempts, &result, &by, &byKind, &byAzp, &byKnown, &client, &spec, &profileGen, &rv, &created, &updated, &started)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, AgentJob{}, errV1NotFound
	}
	if err != nil {
		return 0, AgentJob{}, err
	}
	j := AgentJob{APIVersion: apiGroupVersion, Kind: "AgentJob"}
	j.Metadata = ObjectMeta{Name: "job-" + strconv.FormatInt(id, 10), Namespace: ns, ResourceVersion: strconv.FormatInt(rv, 10), Generation: 1, CreationTimestamp: &created}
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
	st.CreatedBy = Actor{Name: by, ClientID: byAzp}
	if byKind != nil {
		st.CreatedBy.Kind = *byKind
	}
	if !byKnown {
		st.CreatedBy = Actor{Kind: "Unknown"}
	}
	if client != "" {
		st.Orderer = &Actor{Kind: "Application", Name: client, ClientID: client}
	}
	if profileGen != nil && j.Spec.AgentProfile != nil {
		st.AgentProfile = &BoundProfile{Namespace: j.Spec.AgentProfile.Namespace, Name: j.Spec.AgentProfile.Name, Generation: *profileGen}
	}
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
	return id, j, nil
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func listJobsV1(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
	ns := r.PathValue("namespace")
	if _, err := jobScope(r.Context(), db, c, ns); err != nil {
		return err
	}
	where, client, subject, err := jobFilter(r, c)
	if err != nil {
		return err
	}
	rows, err := db.pool.Query(r.Context(), `SELECT `+jobCols+where+` ORDER BY j.id`, ns, client, subject)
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
	if _, err := jobScope(r.Context(), db, c, ns); err != nil {
		return err
	}
	where, client, subject, err := jobFilter(r, c)
	if err != nil {
		return err
	}
	_, j, err := scanJob(db.pool.QueryRow(r.Context(), `SELECT `+jobCols+where+byName, ns, client, subject, r.PathValue("name")), ns)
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
	switch {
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
	app, err := jobScope(ctx, db, c, ns)
	// An app's order always resolves every profile in ns, so a second
	// profile for the same app is refused even when one holds the id.
	if c.ClientID != "" && (err == nil || hasReason(err, ReasonUnknownClient)) {
		app, err = s.appProfileByLookup(ctx, db, c, ns)
	}
	if err != nil {
		return err
	}
	// F148: only members of the team that owns the app's profile order through it. An app ordering as itself has no person (#3707).
	if app != nil && c.Kind != kindApplication && !c.in(app.Namespace) {
		return stErr(http.StatusForbidden, ReasonNotTeamMember, "Du er ikke medlem av teamet som eier appen. Bare medlemmer av teamet kan bestille agentjobber gjennom den.")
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
	var p *boundProfile
	ref := in.Spec.AgentProfile
	switch {
	case app != nil && ref != nil && (ref.Namespace != app.Namespace || ref.Name != app.Name):
		return invalid("spec.agentProfile", "must be the profile of the ordering app, %s/%s", app.Namespace, app.Name)
	case app == nil && ref == nil:
		return invalid("spec.agentProfile", "is required")
	case app == nil:
		if ref.Namespace != ns {
			return invalid("spec.agentProfile", "must be a profile in %s", ns)
		}
		p, err = scanLiveProfile(db.pool.QueryRow(ctx, orderableProfileSQL+profileGrantsLiveSQL+` AND r.namespace = $1 AND r.name = $2`, ref.Namespace, ref.Name))
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("spec.agentProfile", "%s/%s is not a published agent profile with active grants", ref.Namespace, ref.Name)
		}
		if err != nil {
			return err
		}
	default:
		p, err = scanLiveProfile(db.pool.QueryRow(ctx, orderableProfileSQL+profileGrantsLiveSQL+` AND r.namespace = $1 AND r.name = $2`, app.Namespace, app.Name))
		if errors.Is(err, pgx.ErrNoRows) {
			return invalid("spec.agentProfile", "%s/%s is not a published agent profile with active grants", app.Namespace, app.Name)
		}
		if err != nil {
			return err
		}
	}
	// Looked up on every order, not only the first: an app taken out of
	// accessPolicy.inbound stops getting jobs (00 del 9 S6).
	clientID, err := s.appClientID(p.identity.Cluster, p.Namespace, p.identity.App)
	if err != nil {
		return err
	}
	if app != nil && clientID != c.ClientID {
		return stErr(http.StatusUnauthorized, ReasonUnknownClient, "the token's client is not the profile's app")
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
	var id int64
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
		// revocation either commits before the check below or waits for the job.
		if _, lockErr := tx.Exec(ctx, `SELECT 1 FROM agent_profile_resources WHERE namespace = $1 AND name = $2 FOR UPDATE`, p.Namespace, p.Name); lockErr != nil {
			return lockErr
		}
		var live bool
		if liveErr := tx.QueryRow(ctx, `SELECT EXISTS (`+orderableProfileSQL+modeSQL(c)+profileGrantsLiveSQL+` AND r.namespace = $1 AND r.name = $2 AND g.generation = $3)`, p.Namespace, p.Name, p.Generation).Scan(&live); liveErr != nil {
			return liveErr
		}
		if !live {
			return invalid("spec.agentProfile", "%s/%s is not a published agent profile with active grants", p.Namespace, p.Name)
		}
		if c.Kind == kindApplication {
			// A same-name twin that committed while this order waited for the profile lock is a retry, not a new order.
			var twin bool
			if twinErr := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1`+jobWhere+byName+`)`, ns, client, subject, name).Scan(&twin); twinErr != nil {
				return twinErr
			}
			if twin {
				return pgx.ErrNoRows
			}
			if limitErr := takeAppOrder(ctx, tx, c.ClientID); limitErr != nil {
				return limitErr
			}
		}
		if bindErr := bindIdentity(ctx, tx, p, clientID); bindErr != nil {
			return bindErr
		}
		insErr := tx.QueryRow(ctx, `INSERT INTO runtime_jobs (team, kind, params, on_expiry, max_attempts, created_by, created_by_kind, created_by_client_id, created_by_oid,
				name, submitted_spec, orderer_client_id, orderer_subject, agent_profile_generation, orderer_issuer, orderer_client, orderer_sub)
			VALUES ($1, $2, $3::jsonb, $4, $5, $6, $7, $15, $9::uuid, $10, $11::jsonb, $8, $12, $13,
				CASE WHEN $8 <> '' THEN $14 END, NULLIF($8, ''), CASE WHEN $8 <> '' THEN $12 END)
			ON CONFLICT (team, orderer_client_id, orderer_subject, name) WHERE name IS NOT NULL DO NOTHING RETURNING id`,
			ns, spec.Type, string(spec.Params), strings.ToLower(spec.OnExpiry), spec.MaxAttempts, actor.Name, actor.Kind, client, c.Oid,
			name, string(specJSON), subject, p.Generation, entraIssuer, c.Azp).Scan(&id)
		if insErr != nil {
			return insErr
		}
		return jobAudit(ctx, tx, caller{Ident: actor.Name, Kind: actor.Kind, Oid: c.Oid, ClientID: c.Azp}, "job_created", ns, id, map[string]any{"name": name, "type": spec.Type, "orderer": client, "agent_profile": p.Namespace + "/" + p.Name, "generation": p.Generation})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// A twin with the same name won the insert.
		return existing()
	}
	if hasReason(err, ReasonRateLimited) {
		w.Header().Set("Retry-After", "60")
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
	where, client, subject, err := jobFilter(r, c)
	if err != nil {
		return err
	}
	rows, err := db.pool.Query(ctx, `SELECT j.id`+where+byName+` LIMIT 2`, ns, client, subject, r.PathValue("name"))
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	switch {
	case len(ids) == 0:
		return errV1NotFound
	case len(ids) > 1:
		// Two service principals of one app ordered the same name; never guess which to stop.
		return stErr(http.StatusConflict, ReasonAlreadyExists, "more than one job of the app is named %s", r.PathValue("name"))
	}
	id := ids[0]
	if err = db.SetJobCommand(ctx, caller{Ident: c.Ident, Kind: c.actor().Kind, Oid: c.Oid, ClientID: c.Azp}, ns, id, cmd, req.Reason); err != nil {
		return err
	}
	_, j, err := scanJob(db.pool.QueryRow(ctx, `SELECT `+jobCols+` FROM runtime_jobs j WHERE j.id = $1`, id), ns)
	if err == nil {
		writeObject(w, http.StatusOK, j)
	}
	return err
}
