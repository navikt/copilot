package vertexproxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// AuditRecord is metadata only. There is deliberately no field that can hold prompt, response, thought text,
// tool data, headers, tokens or upstream error text. Add a field only after privacy review.
type AuditRecord struct {
	Time            time.Time `json:"time"`
	CallID          string    `json:"callId"`
	Team            string    `json:"team"`
	RunUID          string    `json:"runUid"`
	SessionUID      string    `json:"sessionUid"`
	LeaseID         string    `json:"leaseId"`
	Model           string    `json:"model"`
	Project         string    `json:"project"`
	Region          string    `json:"region"`
	Decision        string    `json:"decision"` // admitted, settled, kept, released
	Reason          string    `json:"reason"`   // fixed codes only
	InputTokens     int64     `json:"inputTokens"`
	OutputTokens    int64     `json:"outputTokens"`
	RequestBytes    int       `json:"requestBytes"`
	ReservedMicro   int64     `json:"reservedMicroUsd"`
	SettledMicro    int64     `json:"settledMicroUsd"`
	OverrunMicro    int64     `json:"overrunMicroUsd"`
	LatencyMS       int64     `json:"latencyMs"`
	GoogleRequestID string    `json:"googleRequestId,omitempty"`
}

// Auditor must persist before returning. An error on the admitted record stops the call.
type Auditor interface {
	Record(ctx context.Context, r AuditRecord) error
}

// TokenSource gives a short-lived Google access token for the proxy's own service account.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Deps are the seams to the rest of the system.
type Deps struct {
	Verifier Verifier
	Authz    Authz
	Ledger   Ledger
	Budget   RunBudget
	Audit    Auditor
	Tokens   TokenSource
	// Transport carries the outbound call. Nil means a plain http.Transport without proxy or redirects.
	Transport http.RoundTripper
	// Upstream overrides the base URL in tests only; production leaves it empty for https://Host.
	Upstream string
}

// Handler serves POST /v1/models/{alias}:generateContent. Nothing else.
type Handler struct {
	cfg    Config
	d      Deps
	client *http.Client
	mu     sync.Mutex
	busy   map[string]int // open calls per team and kjøring
}

// MaxCallsPerRun keeps one kjøring from taking every in-flight slot of the runtime (night review S1).
const MaxCallsPerRun = 2

// enter takes one of the kjøring's call slots; false when it already has MaxCallsPerRun open.
func (h *Handler) enter(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy[key] >= MaxCallsPerRun {
		return false
	}
	h.busy[key]++
	return true
}

func (h *Handler) leave(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy[key]--; h.busy[key] <= 0 {
		delete(h.busy, key)
	}
}

// New fails closed: off switch, wrong project, missing price or any missing dependency refuses to build.
func New(cfg Config, d Deps) (*Handler, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if d.Verifier == nil || d.Authz == nil || d.Ledger == nil || d.Budget == nil || d.Audit == nil || d.Tokens == nil {
		return nil, errors.New("all dependencies are required")
	}
	if d.Upstream != "" && !loopbackURL(d.Upstream) {
		return nil, errors.New("upstream override must be a loopback http(s) URL")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	tr := d.Transport
	if tr == nil {
		tr = &http.Transport{Proxy: nil, ForceAttemptHTTP2: true}
	}
	// No redirects, and no transparent retries: a retry is a new reservation made by the caller.
	c := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Handler{cfg: cfg, d: d, client: c, busy: map[string]int{}}, nil
}

// loopbackURL keeps the test-only Upstream override from ever pointing at a real host.
func loopbackURL(s string) bool {
	u, err := url.Parse(s)
	if strings.ContainsAny(s, "#?") { // a bare ? survives only as ForceQuery and a bare # is dropped, so check the raw string
		return false
	}
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}

var pathRe = regexp.MustCompile(`^/v1/models/([a-z0-9-]+):generateContent$`)
var googleIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func reply(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, `{"error":"`+msg+`"}`)
}

// Identical bodies per class so a caller cannot tell why it was refused.
func unauthorized(w http.ResponseWriter) { reply(w, http.StatusUnauthorized, "unauthorized") }
func forbidden(w http.ResponseWriter)    { reply(w, http.StatusForbidden, "forbidden") }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := h.cfg.Now()
	m := pathRe.FindStringSubmatch(r.URL.Path)
	// RawPath is set when the path has encoded forms such as %2e or %3a; none are accepted.
	if m == nil || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.Fragment != "" {
		reply(w, http.StatusNotFound, "not_found")
		return
	}
	if r.Method != http.MethodPost || len(r.Header.Values("Content-Encoding")) > 0 || !isJSON(r.Header.Get("Content-Type")) {
		reply(w, http.StatusBadRequest, "bad_request")
		return
	}

	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || bearer == "" {
		unauthorized(w)
		return
	}
	cl, err := h.d.Verifier.Verify(r.Context(), bearer)
	if errors.Is(err, ErrInvalidToken) {
		unauthorized(w)
		return
	}
	if err != nil {
		reply(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	act, ok := h.cfg.actor(cl, start)
	if !ok {
		unauthorized(w)
		return
	}

	// Kjøring and lease first, so only a live kjøring can learn that a model is denied.
	g, err := h.d.Authz.Authorize(r.Context(), act, m[1])
	switch {
	case errors.Is(err, ErrNoAccess):
		forbidden(w)
		return
	case err != nil || g.Team != act.Team || g.RunUID != act.RunUID || g.LeaseID == "" || g.Lease == nil:
		reply(w, http.StatusServiceUnavailable, "unavailable")
		return
	}

	// Model: exact match on the alias; Carbon and everything else is a plain 403.
	if m[1] != NeonAlias {
		forbidden(w)
		return
	}
	runKey := g.Team + "\x00" + g.RunUID
	if !h.enter(runKey) {
		reply(w, http.StatusTooManyRequests, "too_many_calls")
		return
	}
	defer h.leave(runKey)

	// Body is read only after authorization, with a size cap, so unauthenticated callers cannot hold the connection.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.cfg.MaxBodyBytes))
	if err != nil {
		reply(w, http.StatusBadRequest, "bad_request")
		return
	}
	out, err := buildOutbound(body, g.Team, h.cfg.MaxOutputTokens, h.cfg.MaxBodyBytes)
	if err != nil {
		reply(w, http.StatusBadRequest, "bad_request")
		return
	}
	var sent struct {
		GenerationConfig generationConfig `json:"generationConfig"`
	}
	_ = json.Unmarshal(out, &sent)
	// Upper bound: one token per body byte in, the clamped maximum out (thinking counts as output).
	reserve := cost(int64(len(out)), h.cfg.Price.InputPerMTok) + cost(sent.GenerationConfig.MaxOutputTokens, h.cfg.Price.OutputPerMTok)

	callID := newCallID()
	rec := AuditRecord{CallID: callID, Team: g.Team, RunUID: g.RunUID, SessionUID: g.SessionUID, LeaseID: g.LeaseID,
		Model: ModelNeon, Project: h.cfg.Project, Region: Location, RequestBytes: len(out), ReservedMicro: reserve}
	// Admission is recorded in the same commit as the hold. No record, no hold, no call.
	// The kjøring's cap in fleet-control first; no 200 there, no call.
	detached := context.WithoutCancel(r.Context())
	// Detached: a dropped client must not cut the wait and race the release ahead of the commit.
	if err := h.d.Budget.Reserve(detached, g.RunUID, g.LeaseID, callID, reserve); err != nil {
		if errors.Is(err, ErrCapExceeded) {
			forbidden(w) // a definite refusal: no reservation exists
			return
		}
		// The answer may be lost after fleet-control committed; release so the sweeper does not charge the full hold.
		// shortcut: a 404 only means nothing was visible yet; a reserve still in flight past the client timeout is left to the sweeper, upgrade if that shows up in the audit.
		_ = h.d.Budget.Release(detached, g.RunUID, g.LeaseID, callID)
		reply(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	err = h.d.Ledger.Reserve(r.Context(), g.Team, callID, reserve, start, func() error {
		if !h.audit(r.Context(), rec, "admitted", "ok", start) {
			return errors.New("audit unavailable")
		}
		return nil
	})
	if err != nil {
		_ = h.d.Budget.Release(detached, g.RunUID, g.LeaseID, callID) // nothing was sent
		if errors.Is(err, ErrCapExceeded) {
			forbidden(w)
			return
		}
		reply(w, http.StatusServiceUnavailable, "unavailable")
		return
	}

	// A panic after Reserve must not leave the hold open: close it and keep it charged, since Google may have billed.
	open := true
	defer func() {
		if open {
			_ = h.d.Ledger.Keep(detached, callID)
			_ = h.d.Budget.Settle(detached, g.RunUID, g.LeaseID, callID, reserve)
		}
	}()
	status, resp, usage, gid, reason := h.dispatch(context.WithoutCancel(r.Context()), g, cl.Expires, out) // a dropped client does not cut the call: it runs to its deadline and settles the real cost (night review S2)
	rec.GoogleRequestID = gid
	rec.InputTokens, rec.OutputTokens = usage.in, usage.out
	switch reason {
	case "ok":
		actual := cost(usage.in, h.cfg.Price.InputPerMTok) + cost(usage.out, h.cfg.Price.OutputPerMTok)
		_, err := h.d.Ledger.Settle(detached, callID, actual)
		err = errors.Join(err, h.d.Budget.Settle(detached, g.RunUID, g.LeaseID, callID, actual))
		open = false
		rec.SettledMicro, rec.OverrunMicro = min(actual, reserve), max(actual-reserve, 0) // from usage, also when a settle fails
		if err != nil {                                                                   // the audit row keeps the actual cost, so the ledger can be reconciled from it
			h.audit(r.Context(), rec, "kept", "settle_failed", start)
			reply(w, http.StatusBadGateway, "settle_failed")
			return
		}
		if !h.audit(r.Context(), rec, "settled", "ok", start) { // spend is settled; withhold the answer so the gap is visible
			reply(w, http.StatusBadGateway, "audit_failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(resp)
	case "model_rejected", "model_auth", "model_quota", "token_failed", "lease_lost_before_send", "token_expired":
		// Refused before any charge can exist: refund in full.
		relErr := errors.Join(h.d.Ledger.Release(detached, callID), h.d.Budget.Release(detached, g.RunUID, g.LeaseID, callID))
		open = false
		if relErr != nil {
			rec.SettledMicro = reserve
			h.audit(r.Context(), rec, "kept", "ledger_failed", start)
			reply(w, http.StatusBadGateway, "ledger_failed")
			return
		}
		h.audit(r.Context(), rec, "released", reason, start)
		if reason == "token_expired" { // uniform body: do not tell the caller why
			unauthorized(w)
			return
		}
		reply(w, status, reason)
	default:
		if usage.known { // lease lost or cancelled after the answer was decoded: withhold it, settle its real cost
			actual := cost(usage.in, h.cfg.Price.InputPerMTok) + cost(usage.out, h.cfg.Price.OutputPerMTok)
			_, err := h.d.Ledger.Settle(detached, callID, actual)
			err = errors.Join(err, h.d.Budget.Settle(detached, g.RunUID, g.LeaseID, callID, actual))
			open = false
			rec.SettledMicro, rec.OverrunMicro = min(actual, reserve), max(actual-reserve, 0)
			decision := "settled"
			if err != nil {
				decision, reason = "kept", "settle_failed"
			}
			h.audit(r.Context(), rec, decision, reason, start)
			reply(w, status, reason)
			return
		}
		// Transport error, 5xx, missing usage: Google may have charged. Keep the hold, which in
		// fleet-control is a settle at the hold.
		keepErr := errors.Join(h.d.Ledger.Keep(detached, callID), h.d.Budget.Settle(detached, g.RunUID, g.LeaseID, callID, reserve))
		open = false
		if keepErr != nil {
			reason = "ledger_failed"
		}
		rec.SettledMicro = reserve
		h.audit(r.Context(), rec, "kept", reason, start)
		reply(w, status, reason)
	}
}

// usage is the decoded token count; known is false when no trustworthy count arrived.
type usage struct {
	in, out int64
	known   bool
}

// dispatch builds the one outbound POST. Project, location, host, model ID and path come from config only.
func (h *Handler) dispatch(parent context.Context, g Grant, tokenExp time.Time, body []byte) (int, []byte, usage, string, string) {
	// The call cannot outlive the caller's token.
	d := h.cfg.CallDeadline
	if left := tokenExp.Sub(h.cfg.Now()); left < d {
		if left <= 0 { // expired between admission and send; nothing sent
			return http.StatusUnauthorized, nil, usage{}, "", "token_expired"
		}
		d = left
	}
	ctx, cancel := context.WithTimeout(parent, d)
	defer cancel()
	lost := make(chan struct{})
	go func() { // cancel the open call when the lease, grant or kjøring state changes, or the lease runs out
		t := time.NewTicker(h.cfg.RevalidateEvery)
		defer t.Stop()
		end := time.NewTimer(time.Hour)
		defer end.Stop()
		var changed <-chan struct{}
		// arm re-reads the generation's end, also an earlier one, and the channel for its next change.
		// false: the generation is dead or past its end.
		arm := func() bool {
			until, ch, live := g.Lease.State()
			if !live {
				return false
			}
			changed = ch
			end.Reset(time.Until(until))
			return true
		}
		stop := func() {
			if ctx.Err() == nil {
				close(lost)
				cancel()
			}
		}
		if !arm() {
			stop()
			return
		}
		// Revalidation runs beside this loop, so the lease timer can cancel the call while a lookup is still out.
		// Its verdict reaches this loop and every other call through Leases, not through res.
		res := make(chan error, 1)
		busy := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !busy {
					busy = true
					go func() { res <- h.d.Authz.Revalidate(ctx, g) }()
				}
				continue
			case err := <-res:
				busy = false
				// Only a verdict stops the call. An outage keeps it until the lease end already confirmed (S3).
				if errors.Is(err, ErrNoAccess) {
					stop()
					return
				}
			case <-end.C:
			case <-changed:
			}
			if !arm() {
				stop()
				return
			}
		}
	}()

	tok, err := h.d.Tokens.Token(ctx)
	if err != nil || tok == "" {
		return http.StatusBadGateway, nil, usage{}, "", "token_failed"
	}
	// Last check before bytes leave; nothing is sent yet, so a failure releases the hold.
	if h.d.Authz.Revalidate(ctx, g) != nil {
		return http.StatusServiceUnavailable, nil, usage{}, "", "lease_lost_before_send"
	}
	base := "https://" + Host
	if h.d.Upstream != "" {
		base = h.d.Upstream
	}
	u := base + "/v1/projects/" + h.cfg.Project + "/locations/" + Location + "/publishers/google/models/" + NeonVertexID + ":generateContent"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return http.StatusBadGateway, nil, usage{}, "", "upstream_error"
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	// Another lookup may end the lease after Revalidate unlocks, before the watcher runs; nothing is sent yet.
	if _, _, live := g.Lease.State(); !live || ctx.Err() != nil {
		return http.StatusServiceUnavailable, nil, usage{}, "", "lease_lost_before_send"
	}
	resp, err := h.client.Do(req)
	if err != nil {
		select {
		case <-lost:
			return http.StatusServiceUnavailable, nil, usage{}, "", "lease_lost"
		default:
		}
		return http.StatusBadGateway, nil, usage{}, "", "upstream_error"
	}
	defer func() { _ = resp.Body.Close() }()
	gid := resp.Header.Get("X-Goog-Request-Id")
	if !googleIDRe.MatchString(gid) {
		gid = ""
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return http.StatusBadGateway, nil, usage{}, gid, "model_auth" // never passed through as 401/403
	case http.StatusTooManyRequests:
		return http.StatusBadGateway, nil, usage{}, gid, "model_quota"
	case http.StatusBadRequest, http.StatusNotFound:
		return http.StatusBadGateway, nil, usage{}, gid, "model_rejected"
	default:
		return http.StatusBadGateway, nil, usage{}, gid, "upstream_error"
	}
	buf, err := io.ReadAll(io.LimitReader(resp.Body, h.cfg.MaxResponseBytes+1))
	if err != nil || int64(len(buf)) > h.cfg.MaxResponseBytes {
		select {
		case <-lost:
			return http.StatusServiceUnavailable, nil, usage{}, gid, "lease_lost"
		default:
		}
		return http.StatusBadGateway, nil, usage{}, gid, "response_unreadable"
	}
	var rb struct {
		Raw struct {
			Prompt     *int64 `json:"promptTokenCount"`
			Candidates *int64 `json:"candidatesTokenCount"`
			Thoughts   *int64 `json:"thoughtsTokenCount"`
			Total      *int64 `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if json.Unmarshal(buf, &rb) != nil {
		return http.StatusBadGateway, nil, usage{}, gid, "usage_missing"
	}
	um := rb.Raw
	// Usage is untrusted. The total must be present and reconcile with the parts, so thinking tokens
	// cannot be dropped silently; anything else keeps the hold.
	const sane = 1 << 30
	if um.Prompt == nil || um.Total == nil || *um.Prompt < 0 || *um.Total < *um.Prompt || *um.Total > sane {
		return http.StatusBadGateway, nil, usage{}, gid, "usage_missing"
	}
	// proto3 JSON omits zero values, so a missing candidate or thought count is 0; the total must still reconcile.
	var th, cand int64
	if um.Candidates != nil {
		cand = *um.Candidates
		if cand < 0 || cand > sane {
			return http.StatusBadGateway, nil, usage{}, gid, "usage_missing"
		}
	}
	if um.Thoughts != nil {
		th = *um.Thoughts
		if th > sane {
			return http.StatusBadGateway, nil, usage{}, gid, "usage_missing"
		}
	}
	out := *um.Total - *um.Prompt
	if th < 0 || out < cand+th || *um.Prompt > sane {
		return http.StatusBadGateway, nil, usage{}, gid, "usage_missing"
	}
	// Checked here, not only by the watcher, so a watcher that has not run yet cannot let a result through after
	// the lease ended or the call was cancelled. The answer is withheld, but its known cost is settled.
	got := usage{*um.Prompt, out, true}
	_, _, live := g.Lease.State()
	select {
	case <-lost:
		live = false // the watcher stopped the call: lease ended or its revalidation failed
	default:
	}
	if !live {
		return http.StatusServiceUnavailable, nil, got, gid, "lease_lost"
	}
	// Ask fleet-control once more before the result leaves: a revoke inside the 5 s poll window must still
	// withhold it. Bytes already sent cannot be recalled, so this is the last point that can. An outage
	// withholds too (fail closed); the known cost is settled either way.
	if h.d.Authz.Revalidate(ctx, g) != nil {
		return http.StatusServiceUnavailable, nil, got, gid, "lease_lost"
	}
	if ctx.Err() != nil {
		return http.StatusBadGateway, nil, got, gid, "cancelled"
	}
	return http.StatusOK, buf, got, gid, "ok"
}

func (h *Handler) audit(ctx context.Context, r AuditRecord, decision, reason string, start time.Time) bool {
	r.Time, r.Decision, r.Reason = h.cfg.Now().UTC(), decision, reason
	r.LatencyMS = r.Time.Sub(start).Milliseconds()
	// Detached from the request: a disconnecting client must not drop the audit row.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return h.d.Audit.Record(ctx, r) == nil
}

// cost rounds up so a reservation is never below the real price.
func cost(tokens, perMTok int64) int64 { return (tokens*perMTok + 999_999) / 1_000_000 }

func isJSON(ct string) bool {
	return ct == "application/json" || strings.HasPrefix(ct, "application/json;")
}

// newCallID is a random lowercase UUID, also the reservation ID in fleet-control.
func newCallID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
