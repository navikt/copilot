//lint:file-ignore U1000 shortcut: the agentøkt routes of PR2 (#3812) call these; drop the ignore there.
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

// The person's token for MCP in a kjøring (#3812, okter-design part 6 and 14.16). When a person
// starts or continues an agentøkt, fleet-control exchanges the person's token at Texas for an OBO
// token to fleet-gateway, seals it with its own Cloud KMS key under AAD (runUID, oid, expiry) and
// stores it on the new kjøring. fleet-gateway fetches it with its own app token for the live pair
// (runUID, leaseID), and only while oid is the agentøkt's person. It is deleted when the kjøring
// ends; the sweep deletes what passed its expiry. The token never reaches logs, errors or the
// audit trail, and plaintext is never stored.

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
// NAIS_TOKEN_EXCHANGE_ENDPOINT. All unset: off, and no kjøring gets MCP. Only some set, or a bad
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
	// No redirects: a 307 would replay a body that holds the person's token or the plaintext.
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &ordererTokens{
		sealer: &cloudKMS{key: key, client: client, base: "https://cloudkms.googleapis.com/v1/", tokenURL: metadataTokenURL},
		obo:    &texasOBO{endpoint: endpoint, target: target, client: client},
	}, nil
}

// runTokenAAD binds a sealed token to its kjøring, person and expiry: a blob moved to another run's
// row, a row whose oid was changed, or one whose expires_at was pushed out does not open.
func runTokenAAD(runUID, oid string, expiresAt time.Time) []byte {
	return fmt.Appendf(nil, "fleet-run-token/v1|run=%s|oid=%s|exp=%d", runUID, oid, expiresAt.Unix())
}

// tokenExp reads exp and oid from the token's payload. The token comes from Texas, so it is not verified here;
// exp, not now + expires_in, because Texas may hand out a cached, partly used token.
func tokenExp(tok string) (time.Time, string, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}, "", errors.New("not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, "", errors.New("bad JWT payload")
	}
	var c struct {
		Exp json.Number `json:"exp"`
		Oid string      `json:"oid"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return time.Time{}, "", errors.New("bad JWT payload")
	}
	exp, err := c.Exp.Int64()
	if err != nil || exp <= 0 {
		return time.Time{}, "", errors.New("JWT has no exp")
	}
	return time.Unix(exp, 0), c.Oid, nil
}

// ordererCallTimeout bounds each Texas and KMS call; ordererReserve is left of the request's deadline for
// writing the kjøring, so a slow dependency gives a kjøring without MCP, never a failed request.
const (
	ordererCallTimeout = 2 * time.Second
	ordererReserve     = time.Second
)

// callCtx bounds one remote call by ordererCallTimeout and by what the request has left after the reserve.
// ok is false when nothing is left: the call is not made.
func callCtx(ctx context.Context) (context.Context, context.CancelFunc, bool) {
	budget := ordererCallTimeout
	if dl, has := ctx.Deadline(); has {
		budget = min(budget, time.Until(dl)-ordererReserve)
	}
	if budget <= 0 {
		return ctx, func() {}, false
	}
	c, cancel := context.WithTimeout(ctx, budget)
	return c, cancel, true
}

// sealedToken is the outcome of preparing a token before the request's transaction: sealed and its
// expiry, or the reason there is none.
type sealedToken struct {
	sealed    []byte
	expiresAt time.Time
	cause     string
}

// prepare exchanges and seals for runUID before any lock is taken, so Texas and KMS latency never
// holds the kill switch or profile locks. It never fails the request; cause says why there is no token.
func (o *ordererTokens) prepare(ctx context.Context, authorization, runUID, oid string, deadline time.Time) sealedToken {
	cctx, cancel, ok := callCtx(ctx)
	if !ok {
		cancel()
		return sealedToken{cause: "obo_failed"}
	}
	userToken, _ := strings.CutPrefix(authorization, "Bearer ")
	tok, err := o.obo.Exchange(cctx, userToken)
	cancel()
	if err != nil {
		return sealedToken{cause: "obo_failed"}
	}
	exp, tokOid, err := tokenExp(tok)
	if err != nil {
		return sealedToken{cause: "token_invalid"}
	}
	// The exchanged token must be the agentøkt's person's: never seal someone else's token under their oid.
	if oid == "" || tokOid != oid {
		return sealedToken{cause: "oid_mismatch"}
	}
	// Under minTokenLife left: create and messages run without MCP, decision refuses (part 6.3).
	if exp.Before(time.Now().Add(minTokenLife)) {
		return sealedToken{cause: causeTokenTooShort}
	}
	// Never longer than the kjøring may run; whole seconds, because expires_at is in the AAD.
	expiresAt := deadline
	if exp.Before(expiresAt) {
		expiresAt = exp
	}
	expiresAt = expiresAt.Truncate(time.Second)
	if !expiresAt.Add(-tokenMargin).After(time.Now()) {
		return sealedToken{cause: "token_invalid"}
	}
	cctx, cancel, ok = callCtx(ctx)
	defer cancel()
	if !ok {
		return sealedToken{cause: "kms_failed"}
	}
	sealed, err := o.sealer.Seal(cctx, []byte(tok), runTokenAAD(runUID, oid, expiresAt))
	if err != nil {
		return sealedToken{cause: "kms_failed"}
	}
	return sealedToken{sealed: sealed, expiresAt: expiresAt}
}

// persist writes the prepared token, or the reason there is none, in the transaction that creates
// the kjøring, so it is never claimable before its MCP state is final. Plaintext is never stored.
func (st sealedToken) persist(ctx context.Context, tx pgx.Tx, runUID, oid string) error {
	if st.cause != "" {
		slog.Warn("kjøring started without MCP", "run", runUID, "reason", st.cause)
		if _, err := tx.Exec(ctx, `UPDATE agent_runs SET mcp_reason = $2 WHERE uid = $1`, runUID, st.cause); err != nil {
			return err
		}
		return runAudit(ctx, tx, runSystem, "run_token_unavailable", runUID, map[string]any{"reason": st.cause})
	}
	if _, err := tx.Exec(ctx, `INSERT INTO run_tokens (run_uid, oid, sealed, expires_at) VALUES ($1, $2, $3, $4)`, runUID, oid, st.sealed, st.expiresAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_runs SET mcp_until = $2 WHERE uid = $1`, runUID, st.expiresAt.Add(-tokenMargin)); err != nil {
		return err
	}
	return runAudit(ctx, tx, runSystem, "run_token_stored", runUID, map[string]any{"expires_at": st.expiresAt.UTC()})
}

// tokenAudit records a fetch. A pair that names no kjøring still gets a row, without agentøkt ids.
// The person's oid is never in it, because the audit line also goes to Loki.
func tokenAudit(ctx context.Context, tx pgx.Tx, runUID string, detail map[string]any) error {
	err := runAudit(ctx, tx, runSystem, "run_token_fetch", runUID, detail)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.InsertAudit(ctx, tx, store.AuditRow{Actor: runSystem.Ident, ActorKind: runSystem.Kind, Action: "run_token_fetch", ResourceKind: "AgentRun", RunUID: runUID, Detail: auditRequestDetail(ctx, detail)})
	}
	return err
}

// OrdererTokenResponse is the body of GET /internal/v1/runtime/orderertokens (contract for fleet-gateway).
type OrdererTokenResponse struct {
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
	OrdererOid string    `json:"orderer_oid"`
	// RunUID and LeaseID are the live pair the token was served under; fleet-gateway binds its cache to them.
	RunUID  string `json:"run_uid"`
	LeaseID string `json:"lease_id"`
}

// leasePair reads run_uid and lease_id, answering 400 for anything but two lowercase UUIDs.
func leasePair(w http.ResponseWriter, r *http.Request) (run, lease string, ok bool) {
	q := r.URL.Query()
	run, lease = q.Get("run_uid"), q.Get("lease_id")
	if len(q["run_uid"]) != 1 || len(q["lease_id"]) != 1 || validLease(run, lease) != nil {
		http.Error(w, "run_uid and lease_id must be lowercase UUIDs", http.StatusBadRequest)
		return "", "", false
	}
	return run, lease, true
}

// ordererToken serves fleet-gateway: 200 with the token for a live pair whose stored oid is the
// agentøkt's person, 404 for everything else (one answer for unknown, stale and foreign, so the
// gateway learns nothing more), and 503 when the database, KMS or the audit write fails. Every answer
// after the query check is audited.
func (s *server) ordererToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	runUID, leaseID, ok := leasePair(w, r)
	if !ok {
		return
	}
	db, _ := s.runs().(*DB)
	if db == nil || s.orderer == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	audit := func(outcome string) bool {
		err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
			return tokenAudit(ctx, tx, runUID, map[string]any{"lease_id": leaseID, "outcome": outcome, "caller": callerOf(ctx).azp})
		})
		if err != nil {
			slog.Error("run token audit failed", "run", logSafe(runUID), "error", logSafe(err.Error()))
			http.Error(w, "audit unavailable", http.StatusServiceUnavailable)
			return false
		}
		return true
	}
	var (
		sealed    []byte
		oid       string
		expiresAt time.Time
	)
	// One statement with the lease lookup's conditions: a lease that ends, or a row the sweep deletes,
	// is either seen before or not at all.
	q := runTokenSQL
	err := db.pool.QueryRow(ctx, q, runUID, leaseID).Scan(&sealed, &oid, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		if audit("no_live_token") {
			http.Error(w, "no person token for this lease", http.StatusNotFound)
		}
		return
	}
	if err != nil {
		slog.Error("run token lookup failed", "run", logSafe(runUID), "error", logSafe(err.Error()))
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	octx, ocancel := context.WithTimeout(ctx, ordererCallTimeout)
	plain, err := s.orderer.sealer.Open(octx, sealed, runTokenAAD(runUID, oid, expiresAt))
	ocancel()
	if err != nil {
		slog.Error("run token could not be opened", "run", logSafe(runUID), "error", logSafe(err.Error()))
		if audit("kms_error") {
			http.Error(w, "person token unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	// KMS took time: the pair, the row, the person and the expiry are checked again in the
	// transaction that audits the answer.
	live := false
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		var still []byte
		switch qErr := tx.QueryRow(ctx, q+` AND t.expires_at = $3 AND t.oid = $4 FOR SHARE OF t`, runUID, leaseID, expiresAt, oid).Scan(&still, new(string), new(time.Time)); {
		case errors.Is(qErr, pgx.ErrNoRows):
		case qErr != nil:
			return qErr
		default:
			live = bytes.Equal(still, sealed)
		}
		outcome := "served"
		if !live {
			outcome = "ended_during_fetch"
		}
		return tokenAudit(ctx, tx, runUID, map[string]any{"lease_id": leaseID, "outcome": outcome, "caller": callerOf(ctx).azp})
	})
	switch {
	case err != nil:
		slog.Error("run token audit failed", "run", logSafe(runUID), "error", logSafe(err.Error()))
		http.Error(w, "audit unavailable", http.StatusServiceUnavailable)
	case !live:
		http.Error(w, "no person token for this lease", http.StatusNotFound)
	default:
		writeJSON(w, OrdererTokenResponse{Token: string(plain), ExpiresAt: expiresAt.UTC(), OrdererOid: oid, RunUID: runUID, LeaseID: leaseID})
	}
}

// liveLeaseFrom is the FROM and WHERE of the live pair (run $1, lease $2), shared by the lease lookup
// and the token fetch so both refuse the same pairs: the lease held and unexpired, the kjøring Running
// before its deadline, the agentøkt open, no kill switch in scope, the profile generation still live,
// and the runtime still bound to the team. Aliases: ru run, l lease, s agentøkt.
const liveLeaseFrom = `FROM run_leases l JOIN agent_runs ru ON ru.uid = l.run_uid JOIN agent_sessions s ON s.uid = ru.session_uid
	WHERE ru.uid = $1::uuid AND l.lease_id = $2::uuid
	  AND l.ended_at IS NULL AND l.expires_at > clock_timestamp() AND ru.deadline > clock_timestamp()
	  AND ru.state = 'Running' AND s.closed_at IS NULL AND NOT ` + sessionExpiredSQL + `
	  AND NOT ` + runSwitchOn + ` AND ` + runProfileLive + `
	  AND EXISTS (SELECT 1 FROM runtime_bindings b WHERE b.client_id = l.runtime AND b.state = 'approved' AND s.namespace = ANY(b.teams))`

// runTokenSQL selects the token of the live pair only while its oid is the agentøkt's person and it
// has not expired.
var runTokenSQL = `SELECT t.sealed, t.oid, t.expires_at ` + strings.Replace(liveLeaseFrom, "FROM run_leases l", "FROM run_tokens t JOIN run_leases l ON l.run_uid = t.run_uid", 1) + `
	  AND s.person_oid IS NOT NULL AND t.oid = s.person_oid AND t.expires_at > clock_timestamp()`

// SweepRunTokens deletes tokens past their expiry, and any left on a kjøring that has ended (endRun
// deletes them in the same transaction; this is the backstop), one audit row each. A live kjøring's
// unexpired token is never touched, queued or running.
func (d *DB) SweepRunTokens(ctx context.Context) (int, error) {
	total := 0
	for {
		n, err := d.sweepRunTokenBatch(ctx)
		total += n
		if err != nil || n < runTokenSweepBatch {
			return total, err
		}
	}
}

// runTokenSweepBatch bounds one sweep transaction, so a backlog commits in parts instead of timing out whole.
var runTokenSweepBatch = 100

func (d *DB) sweepRunTokenBatch(ctx context.Context) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH gone AS (
			SELECT t.run_uid, CASE WHEN t.expires_at <= clock_timestamp() THEN 'expired' ELSE 'run_ended' END AS reason
			FROM run_tokens t JOIN agent_runs ru ON ru.uid = t.run_uid
			WHERE t.expires_at <= clock_timestamp() OR ru.state NOT IN ('Queued', 'Running')
			LIMIT `+strconv.Itoa(runTokenSweepBatch)+` FOR UPDATE OF t SKIP LOCKED)
		DELETE FROM run_tokens t USING gone WHERE t.run_uid = gone.run_uid RETURNING gone.run_uid::text, gone.reason`)
		if err != nil {
			return err
		}
		type del struct{ run, reason string }
		dels, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (del, error) {
			var x del
			return x, row.Scan(&x.run, &x.reason)
		})
		if err != nil {
			return err
		}
		for _, x := range dels {
			if err := runAudit(ctx, tx, runSystem, "run_token_deleted", x.run, map[string]any{"reason": x.reason}); err != nil {
				return err
			}
		}
		n = len(dels)
		return nil
	})
	return n, err
}

// McpStatus is what a kjøring's status says about MCP; absent when the kjøring never asked for it.
type McpStatus struct {
	Available bool       `json:"available"`
	Until     *time.Time `json:"until,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Message   string     `json:"message,omitempty"`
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

// logSafe strips line breaks so a request value can never start a forged log line.
func logSafe(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", ""), "\r", "")
}
