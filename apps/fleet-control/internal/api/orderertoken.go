package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// The person's token for MCP in an agent job (#3744; MCP pilot design parts 2, 5 and 7).
// When a person orders a job through my-copilot, fleet-control exchanges the person's token
// at Texas for an OBO token to fleet-gateway, seals it with its own Cloud KMS key and stores it
// for attempt 1 only. fleet-gateway fetches it with its own app token for a live attempt-1 lease.
// The token never reaches logs, errors or the audit trail, and plaintext is never stored.

// ordererAttempt is the only attempt that gets the person's token (phase 1).
const ordererAttempt = 1

// tokenSealer encrypts with additional authenticated data; Open fails when aad differs.
type tokenSealer interface {
	Seal(ctx context.Context, plaintext, aad []byte) ([]byte, error)
	Open(ctx context.Context, sealed, aad []byte) ([]byte, error)
}

// oboExchanger exchanges the person's token for one to fleet-gateway.
type oboExchanger interface {
	Exchange(ctx context.Context, userToken string) (string, error)
}

type ordererTokens struct {
	sealer tokenSealer
	obo    oboExchanger
}

var (
	kmsKeyRe    = regexp.MustCompile(`^projects/[a-z][-a-z0-9]{4,28}[a-z0-9]/locations/[a-z0-9-]+/keyRings/[A-Za-z0-9_-]{1,63}/cryptoKeys/[A-Za-z0-9_-]{1,63}$`)
	oboTargetRe = regexp.MustCompile(`^api://[a-z0-9-]+\.[a-z0-9-]+\.[a-z0-9-]+/\.default$`)
)

// ordererTokensFromEnv reads FLEET_ORDERER_TOKEN_KMS_KEY, FLEET_ORDERER_OBO_TARGET and
// NAIS_TOKEN_EXCHANGE_ENDPOINT. All unset: off, and no job gets MCP. Only some set, or a bad
// value: an error, so a half-configured pod does not start.
func ordererTokensFromEnv() (*ordererTokens, error) {
	key := os.Getenv("FLEET_ORDERER_TOKEN_KMS_KEY")
	target := os.Getenv("FLEET_ORDERER_OBO_TARGET")
	endpoint := os.Getenv("NAIS_TOKEN_EXCHANGE_ENDPOINT")
	if key == "" && target == "" {
		return nil, nil
	}
	if !kmsKeyRe.MatchString(key) {
		return nil, errors.New("FLEET_ORDERER_TOKEN_KMS_KEY must be projects/<p>/locations/<l>/keyRings/<r>/cryptoKeys/<k>")
	}
	if !oboTargetRe.MatchString(target) {
		return nil, errors.New("FLEET_ORDERER_OBO_TARGET must be api://<cluster>.<namespace>.<app>/.default")
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return nil, errors.New("FLEET_ORDERER_TOKEN_KMS_KEY needs NAIS_TOKEN_EXCHANGE_ENDPOINT (azure.application.enabled)")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	return &ordererTokens{
		sealer: &cloudKMS{key: key, client: client, base: "https://cloudkms.googleapis.com/v1/", tokenURL: metadataTokenURL},
		obo:    &texasOBO{endpoint: endpoint, target: target, client: client},
	}, nil
}

// ordererAAD binds a sealed token to its job, person and attempt: a blob moved to another row does not open.
func ordererAAD(job int64, oid string, attempt int) []byte {
	return fmt.Appendf(nil, "fleet-orderer-token/v1|job=%d|oid=%s|attempt=%d", job, oid, attempt)
}

// tokenExp reads exp from the token's payload. The token comes from Texas, so it is not verified here;
// exp, not now + expires_in, because Texas may hand out a cached, partly used token.
func tokenExp(tok string) (time.Time, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}, errors.New("not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, errors.New("bad JWT payload")
	}
	var c struct {
		Exp json.Number `json:"exp"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return time.Time{}, errors.New("bad JWT payload")
	}
	exp, err := c.Exp.Int64()
	if err != nil || exp <= 0 {
		return time.Time{}, errors.New("JWT has no exp")
	}
	return time.Unix(exp, 0), nil
}

// attach gets, seals and stores the person's token for a job just ordered. It never refuses the
// order: on any failure the job runs without MCP, with the reason on the job and in the audit trail.
func (o *ordererTokens) attach(ctx context.Context, db *DB, authorization string, job int64, team, oid string, orderedAt time.Time) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var (
		reason    string
		sealed    []byte
		expiresAt time.Time
	)
	userToken, _ := strings.CutPrefix(authorization, "Bearer ")
	tok, err := o.obo.Exchange(ctx, userToken)
	switch {
	case err != nil:
		reason = "obo_failed"
	default:
		exp, expErr := tokenExp(tok)
		// Never longer than the job may run.
		expiresAt = orderedAt.Add(db.maxRuntimeOrDefault())
		if exp.Before(expiresAt) {
			expiresAt = exp
		}
		if expErr != nil || !expiresAt.After(time.Now()) {
			reason = "token_invalid"
			break
		}
		if sealed, err = o.sealer.Seal(ctx, []byte(tok), ordererAAD(job, oid, ordererAttempt)); err != nil {
			reason = "kms_failed"
		}
	}
	if reason != "" {
		slog.Warn("job ordered without MCP", "job", job, "team", team, "reason", reason)
	}
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if reason != "" {
			if _, txErr := tx.Exec(ctx, `UPDATE runtime_jobs SET mcp_reason = $2 WHERE id = $1`, job, reason); txErr != nil {
				return txErr
			}
			return ordererAudit(ctx, tx, "orderer_token_unavailable", team, job, map[string]any{"reason": reason})
		}
		if _, txErr := tx.Exec(ctx, `INSERT INTO runtime_orderer_tokens (job_id, attempt, sealed, expires_at) VALUES ($1, $2, $3, $4)`, job, ordererAttempt, sealed, expiresAt); txErr != nil {
			return txErr
		}
		if _, txErr := tx.Exec(ctx, `UPDATE runtime_jobs SET mcp_until = $2 WHERE id = $1`, job, expiresAt); txErr != nil {
			return txErr
		}
		return ordererAudit(ctx, tx, "orderer_token_stored", team, job, map[string]any{"attempt": ordererAttempt, "expires_at": expiresAt.UTC()})
	})
	if err != nil {
		// The job stays without MCP: no row, and the status shows no MCP time.
		slog.Error("storing the orderer token failed", "job", job, "team", team, "error", err)
	}
}

var ordererSystem = caller{Kind: "System", Ident: "fleet-control"}

// ordererAudit records storing, fetching and deleting. The person's oid is on the job row, not here,
// because the audit line also goes to Loki.
func ordererAudit(ctx context.Context, tx pgx.Tx, action, team string, job int64, detail map[string]any) error {
	return store.InsertAudit(ctx, tx, jobAuditRow(ordererSystem, action, team, job, detail))
}

// OrdererTokenResponse is the body of GET /internal/v1/runtime/orderertokens (contract for fleet-gateway, #3745).
type OrdererTokenResponse struct {
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
	OrdererOid string    `json:"orderer_oid"`
}

// ordererToken serves fleet-gateway: 200 with the token for a live attempt-1 lease, 404 for everything
// the lease lookup refuses, plus any attempt but 1 (the row's CHECK), no token or an expired one, and 503 when the database,
// KMS or the audit write fails. Every answer after the query check is audited.
func (s *server) ordererToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	team, jobID, attempt, ok := leaseQuery(w, r)
	if !ok {
		return
	}
	db, _ := s.jobs().(*DB)
	if db == nil || s.orderer == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	audit := func(outcome string) bool {
		err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			return ordererAudit(ctx, tx, "orderer_token_fetch", team, jobID, map[string]any{"attempt": attempt, "outcome": outcome, "caller": callerOf(ctx).azp})
		})
		if err != nil {
			slog.Error("orderer token audit failed", "job", jobID, "team", team, "error", err)
			http.Error(w, "audit unavailable", http.StatusServiceUnavailable)
			return false
		}
		return true
	}
	notFound := func(outcome string) {
		if audit(outcome) {
			http.Error(w, "no orderer token for this lease", http.StatusNotFound)
		}
	}
	var (
		sealed    []byte
		oid       string
		expiresAt time.Time
	)
	// One statement with the lease lookup's conditions: a lease that ends, or a row the sweeper deletes,
	// is either seen before or not at all.
	from := strings.Replace(db.activeLeaseFrom(), "FROM runtime_leases l", "FROM runtime_orderer_tokens t JOIN runtime_leases l ON l.job_id = t.job_id", 1)
	err := db.pool.QueryRow(ctx, `SELECT t.sealed, j.created_by_oid::text, t.expires_at `+from+`
		  AND t.attempt = $3 AND t.expires_at > clock_timestamp() AND j.created_by_oid IS NOT NULL`,
		jobID, team, attempt).Scan(&sealed, &oid, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		notFound("no_live_token")
		return
	}
	if err != nil {
		slog.Error("orderer token lookup failed", "job", jobID, "team", team, "error", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	plain, err := s.orderer.sealer.Open(ctx, sealed, ordererAAD(jobID, oid, attempt))
	if err != nil {
		slog.Error("orderer token could not be opened", "job", jobID, "team", team, "error", err)
		if audit("kms_error") {
			http.Error(w, "orderer token unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	if !audit("served") {
		return
	}
	writeJSON(w, OrdererTokenResponse{Token: string(plain), ExpiresAt: expiresAt.UTC(), OrdererOid: oid})
}

// SweepOrdererTokens deletes tokens that have expired or whose attempt-1 lease is no longer live
// (job ended, cancelled, killed, under a kill switch, lease ended or a later attempt), one audit row each.
func (d *DB) SweepOrdererTokens(ctx context.Context) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH gone AS (
			SELECT t.job_id, j.team, CASE
				WHEN t.expires_at <= clock_timestamp() THEN 'expired'
				WHEN j.state NOT IN ('queued', 'leased') THEN 'job_ended'
				WHEN j.command <> 'continue' THEN 'job_stopping'
				WHEN EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team)) THEN 'kill_switch'
				WHEN j.attempts >= t.attempt THEN 'attempt_ended' END AS reason
			FROM runtime_orderer_tokens t JOIN runtime_jobs j ON j.id = t.job_id
			WHERE t.expires_at <= clock_timestamp() OR j.state NOT IN ('queued', 'leased') OR j.command <> 'continue'
			   OR EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team))
			   OR j.attempts > t.attempt
			   OR (j.attempts = t.attempt AND NOT EXISTS (SELECT 1 FROM runtime_leases l
					WHERE l.job_id = j.id AND l.ended_at IS NULL AND l.expires_at > clock_timestamp()))
			FOR UPDATE OF t)
			DELETE FROM runtime_orderer_tokens t USING gone WHERE t.job_id = gone.job_id RETURNING gone.job_id, gone.team, gone.reason`)
		if err != nil {
			return err
		}
		type del struct {
			job          int64
			team, reason string
		}
		var dels []del
		for rows.Next() {
			var x del
			if err := rows.Scan(&x.job, &x.team, &x.reason); err != nil {
				rows.Close()
				return err
			}
			dels = append(dels, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, x := range dels {
			if err := ordererAudit(ctx, tx, "orderer_token_deleted", x.team, x.job, map[string]any{"reason": x.reason}); err != nil {
				return err
			}
		}
		n = len(dels)
		return nil
	})
	return n, err
}

// McpStatus is what an AgentJob's status says about MCP; absent when the job never asked for it.
type McpStatus struct {
	Available bool       `json:"available"`
	Until     *time.Time `json:"until,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Message   string     `json:"message,omitempty"`
}

func mcpStatus(until *time.Time, reason *string, attempts int, now time.Time) *McpStatus {
	switch {
	case reason != nil:
		return &McpStatus{Reason: ReasonMcpUnavailable, Message: "MCP-tilgang kunne ikke settes opp ved bestilling."}
	case until == nil:
		return nil
	case attempts > ordererAttempt:
		return &McpStatus{Until: until, Reason: ReasonMcpUnavailable, Message: "MCP-tilgang gjelder bare første forsøk."}
	case !now.Before(*until):
		return &McpStatus{Until: until, Reason: ReasonMcpUnavailable, Message: "MCP-tilgangen er utløpt."}
	}
	return &McpStatus{Available: true, Until: until}
}

// texasOBO exchanges at Texas (NAIS_TOKEN_EXCHANGE_ENDPOINT). Errors carry no response body.
type texasOBO struct {
	endpoint, target string
	client           *http.Client
}

func (t *texasOBO) Exchange(ctx context.Context, userToken string) (string, error) {
	if userToken == "" {
		return "", errors.New("no user token")
	}
	payload, err := json.Marshal(map[string]string{"identity_provider": "entra_id", "target": t.target, "user_token": userToken})
	if err != nil {
		return "", err
	}
	var out map[string]any
	if err := postJSON(ctx, t.client, t.endpoint, "", payload, &out); err != nil {
		return "", fmt.Errorf("texas exchange: %w", err)
	}
	tok, _ := out["access_token"].(string)
	if tok == "" {
		return "", errors.New("texas exchange: no access_token")
	}
	return tok, nil
}

const metadataTokenURL = //nolint:gosec // a URL, not a credential
"http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"

// cloudKMS seals with Cloud KMS encrypt/decrypt over REST, authenticated as the pod's Workload Identity
// service account through the GKE metadata server. The key never leaves KMS, and KMS checks the AAD.
// shortcut: fetches a metadata token per call, fine for one call per order and fetch; cache it if KMS load matters.
type cloudKMS struct {
	key, base, tokenURL string
	client              *http.Client
}

func (k *cloudKMS) Seal(ctx context.Context, plaintext, aad []byte) ([]byte, error) {
	var out struct {
		Ciphertext []byte `json:"ciphertext"`
	}
	if err := k.call(ctx, "encrypt", map[string][]byte{"plaintext": plaintext, "additionalAuthenticatedData": aad}, &out); err != nil {
		return nil, err
	}
	if len(out.Ciphertext) == 0 {
		return nil, errors.New("kms encrypt: empty ciphertext")
	}
	return out.Ciphertext, nil
}

func (k *cloudKMS) Open(ctx context.Context, sealed, aad []byte) ([]byte, error) {
	var out struct {
		Plaintext []byte `json:"plaintext"`
	}
	if err := k.call(ctx, "decrypt", map[string][]byte{"ciphertext": sealed, "additionalAuthenticatedData": aad}, &out); err != nil {
		return nil, err
	}
	if len(out.Plaintext) == 0 {
		return nil, errors.New("kms decrypt: empty plaintext")
	}
	return out.Plaintext, nil
}

// call sends in ([]byte values are base64 in JSON, as KMS wants) to key:verb.
func (k *cloudKMS) call(ctx context.Context, verb string, in map[string][]byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.tokenURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := k.client.Do(req) //nolint:gosec // fixed metadata URL
	if err != nil {
		return errors.New("kms: metadata token request failed")
	}
	var mt map[string]any
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&mt)
	_ = resp.Body.Close()
	bearer, _ := mt["access_token"].(string)
	if resp.StatusCode != http.StatusOK || err != nil || bearer == "" {
		return fmt.Errorf("kms: metadata token status %d", resp.StatusCode)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if err := postJSON(ctx, k.client, k.base+k.key+":"+verb, bearer, payload, out); err != nil {
		return fmt.Errorf("kms %s: %w", verb, err)
	}
	return nil
}

// postJSON posts payload and decodes a 200 answer into out. The error names only the status,
// never the body, which may hold a token or an upstream message.
func postJSON(ctx context.Context, client *http.Client, url, bearer string, payload []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return errors.New("bad request URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req) //nolint:gosec // endpoints validated at startup
	if err != nil {
		return errors.New("request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return errors.New("status " + strconv.Itoa(resp.StatusCode))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return errors.New("invalid response")
	}
	return nil
}
