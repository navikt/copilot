package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

const (
	idempotencyHeader = "Idempotency-Key"
	// The my-copilot adapter rebuilds the PUT body from current state, so the body hash
	// alone would change between retries. It sends a hash of the original client request.
	requestHashHeader = "Idempotency-Request-Hash"
	// Answer from a stored key or refuse; never write. For retries with an expired handle.
	replayOnlyHeader = "Idempotency-Replay-Only"
)

var requestHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)

// Postgres errors can include the primary key in their details.
var errIdempotencyDB = errors.New("idempotency store unavailable")

const idempotencyMismatch = "Idempotency-Key was already used with a different request body"

type serverIdempotency struct {
	scope    [6]string
	bodyHash string
	// requestHash is attested by the caller, within its own scope: a wrong value can only
	// replay that caller's own earlier answer.
	requestHash string
	replayOnly  bool
	// shortcut: MCPServer keys lock without azp, the lock pods from before azp was in their key take;
	// drop once no such pod runs.
	lockWithoutAzp bool
	response       idempotencyResponse
	replayed       bool
}

type idempotencyResponse struct {
	status     int
	body, etag string
}

type idempotencyFailure struct {
	Reason  string  `json:"reason"`
	Message string  `json:"message"`
	Causes  []Cause `json:"causes"`
}

func badIdempotencyKey(msg string) *statusError {
	return &statusError{code: http.StatusBadRequest, reason: ReasonBadRequest, msg: msg,
		causes: []Cause{{Field: "idempotency-key", Reason: "FieldValueInvalid", Message: msg}}}
}

// idempotencyShape prefixes the stored key. Bump it when the answer's shape changes, so a stored answer in the
// old shape (v1 held a NAVident in Actor.name, #3717) is never replayed.
const idempotencyShape = "v2:"

func readIdempotency(r *http.Request, c caller, status int) (*serverIdempotency, error) {
	keys, present := r.Header[idempotencyHeader]
	hashes, hashed := r.Header[requestHashHeader]
	only, replayOnly := r.Header[replayOnlyHeader]
	if !present {
		if hashed || replayOnly {
			return nil, badIdempotencyKey(requestHashHeader + " and " + replayOnlyHeader + " need an Idempotency-Key")
		}
		return nil, nil
	}
	if len(keys) != 1 || !idempotencyKeyPattern.MatchString(keys[0]) {
		return nil, badIdempotencyKey("Idempotency-Key must have one value of 1 to 128 characters from A-Z, a-z, 0-9, or ._~-")
	}
	if hashed && (len(hashes) != 1 || !requestHashPattern.MatchString(hashes[0])) {
		return nil, badIdempotencyKey(requestHashHeader + " must have one value of 64 lowercase hex characters")
	}
	if replayOnly && (!hashed || len(only) != 1 || only[0] != "true") {
		return nil, badIdempotencyKey(replayOnlyHeader + ` must be "true" and needs ` + requestHashHeader)
	}
	request, _ := r.Context().Value(apisRequestKey{}).(apisRequest)
	i := &serverIdempotency{
		scope:          [6]string{request.environment, c.Oid, c.Azp, r.Method, r.URL.Path, idempotencyShape + keys[0]},
		replayOnly:     replayOnly,
		lockWithoutAzp: true,
		response:       idempotencyResponse{status: status},
	}
	if hashed {
		i.requestHash = hashes[0]
	}
	return i, nil
}

// lockKey is the advisory lock's key. PostgreSQL text cannot contain NUL separators.
// Without an azp the lock is the one older versions take.
func (i *serverIdempotency) lockKey() string {
	parts := i.scope[:]
	if parts[2] == "" || i.lockWithoutAzp {
		parts = append([]string{parts[0], parts[1]}, parts[3:]...)
	}
	return hex.EncodeToString([]byte(strings.Join(parts, "\x00")))
}

func (i *serverIdempotency) lock(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, i.lockKey()); err != nil {
		return errIdempotencyDB
	}
	return nil
}

const idempotencyScope = `environment = $1 AND actor_oid = $2::uuid AND azp = $3 AND method = $4 AND path = $5 AND key = $6`

type idempotencyDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (i *serverIdempotency) lookup(ctx context.Context, db idempotencyDB, locked bool) (bool, error) {
	args := []any{i.scope[0], i.scope[1], i.scope[2], i.scope[3], i.scope[4], i.scope[5]}
	var hash string
	var stored *string
	var live bool
	var response idempotencyResponse
	fields := `body_hash, request_hash, expires_at > clock_timestamp()`
	dest := []any{&hash, &stored, &live}
	if locked {
		fields += `, status, response, etag`
		dest = append(dest, &response.status, &response.body, &response.etag)
	}
	err := db.QueryRow(ctx, `SELECT `+fields+` FROM idempotency_keys WHERE `+idempotencyScope, args...).Scan(dest...)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, errIdempotencyDB
	case !live:
		if locked {
			if _, err := db.Exec(ctx, `DELETE FROM idempotency_keys WHERE `+idempotencyScope+` AND expires_at <= clock_timestamp()`, args...); err != nil {
				return false, errIdempotencyDB
			}
		}
		return false, nil
	case i.replayOnly && stored == nil:
		// A row from before request_hash cannot be matched without the decoded body.
		return false, nil
	case !i.matches(hash, stored):
		// 409 for MCPServer and AgentSession alike (R6, 9.12).
		return false, &statusError{code: http.StatusConflict, reason: ReasonConflict, msg: idempotencyMismatch,
			causes: []Cause{{Field: "idempotency-key", Reason: ReasonConflict, Message: idempotencyMismatch}}}
	}
	if locked {
		i.response = response
	}
	return locked, nil
}

// matches compares the caller's own request hash when both sides have one, else the controller body hash.
func (i *serverIdempotency) matches(bodyHash string, requestHash *string) bool {
	if i.requestHash != "" && requestHash != nil {
		return *requestHash == i.requestHash
	}
	return bodyHash == i.bodyHash
}

func (i *serverIdempotency) insert(ctx context.Context, tx pgx.Tx, response idempotencyResponse) error {
	const query = `INSERT INTO idempotency_keys (environment, actor_oid, azp, method, path, key, body_hash, status, response, etag, request_hash)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''))`
	if _, err := tx.Exec(ctx, query, i.scope[0], i.scope[1], i.scope[2], i.scope[3], i.scope[4], i.scope[5], i.bodyHash,
		response.status, response.body, response.etag, i.requestHash); err != nil {
		return errIdempotencyDB
	}
	// Another scope may already be replacing an expired row.
	if _, err := tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE ctid IN
		(SELECT ctid FROM idempotency_keys WHERE expires_at <= statement_timestamp()
		 ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED)`); err != nil {
		return errIdempotencyDB
	}
	return nil
}

var (
	afterIdempotencyLock    func()
	beforeIdempotencyWrite  func()
	beforeIdempotencyInsert func() error
)

func (d *DB) submitIdempotent(ctx context.Context, i *serverIdempotency, ns, name string, write func(pgx.Tx) error) error {
	var failure *statusError
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if err := i.lock(ctx, tx); err != nil {
			return err
		}
		if afterIdempotencyLock != nil {
			afterIdempotencyLock()
		}
		found, err := i.lookup(ctx, tx, true)
		if found || err != nil {
			i.replayed = found
			return err
		}
		if i.replayOnly {
			return stErr(http.StatusConflict, ReasonStaleResourceVersion, "no stored answer for this Idempotency-Key; read the resource again")
		}
		mark := store.PendingAudit.Mark(tx.Conn())
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		if beforeIdempotencyWrite != nil {
			beforeIdempotencyWrite()
		}
		if writeErr := write(sp); writeErr != nil {
			se, ok := errors.AsType[*statusError](writeErr)
			if !ok || (se.code != http.StatusConflict && se.code != http.StatusUnprocessableEntity) {
				return writeErr
			}
			if rollbackErr := sp.Rollback(ctx); rollbackErr != nil {
				return rollbackErr
			}
			store.PendingAudit.Truncate(tx.Conn(), mark)
			body, marshalErr := json.Marshal(idempotencyFailure{se.reason, se.msg, se.causes})
			if marshalErr != nil {
				return marshalErr
			}
			failure = se
			return i.insert(ctx, tx, idempotencyResponse{status: se.code, body: string(body)})
		}
		obj, err := serverObject(ctx, sp, ns, name)
		if err != nil {
			return err
		}
		if beforeIdempotencyInsert != nil {
			if hookErr := beforeIdempotencyInsert(); hookErr != nil {
				return hookErr
			}
		}
		body, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		i.response.body, i.response.etag = string(body), serverETag(obj)
		if err := i.insert(ctx, sp, i.response); err != nil {
			return err
		}
		return sp.Commit(ctx)
	})
	if err == nil && failure != nil {
		return failure
	}
	if err == nil && i.replayed && i.response.status >= 400 {
		var saved idempotencyFailure
		if decodeErr := json.Unmarshal([]byte(i.response.body), &saved); decodeErr != nil {
			i.replayed = false
			return errIdempotencyDB
		}
		return &statusError{code: i.response.status, reason: saved.Reason, msg: saved.Message, causes: saved.Causes}
	}
	if err != nil {
		i.replayed = false
	}
	return err
}

// readWriteIdempotency reads the optional key for a write that stores only its successful answer
// (agentøkt create, messages, decision). in is the decoded request; its JSON is the body hash.
func readWriteIdempotency(r *http.Request, c caller, status int, in any) (*serverIdempotency, error) {
	i, err := readIdempotency(r, c, status)
	if i == nil || err != nil {
		return nil, err
	}
	if i.requestHash != "" || i.replayOnly {
		return nil, badIdempotencyKey(requestHashHeader + " and " + replayOnlyHeader + " apply to MCPServer PUT only")
	}
	if c.Oid == "" || c.Azp == "" {
		// The key is scoped per person and app; without both there is no scope to keep it in (fail closed).
		return nil, badIdempotencyKey("Idempotency-Key needs a person token")
	}
	i.lockWithoutAzp = false
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(body)
	i.bodyHash = hex.EncodeToString(hash[:])
	return i, nil
}

// replay locks the key's scope in the write's own transaction and loads a stored answer. Concurrent
// requests with the same key wait here; the second sees the first's answer once it commits.
func (i *serverIdempotency) replay(ctx context.Context, tx pgx.Tx) (bool, error) {
	if i == nil {
		return false, nil
	}
	if err := i.lock(ctx, tx); err != nil {
		return false, err
	}
	found, err := i.lookup(ctx, tx, true)
	i.replayed = found
	return found, err
}

// early answers a retry from a stored answer before the handler's side effects (token exchange); the
// locked replay in the write's transaction still decides a miss.
func (i *serverIdempotency) early(ctx context.Context, db *DB, w http.ResponseWriter) (bool, error) {
	if i == nil {
		return false, nil
	}
	found, err := i.lookup(ctx, db.pool, true)
	if found && err == nil {
		i.replayed = true
		i.write(w, 0, nil)
	}
	return found, err
}

// store saves the successful answer in the write's transaction; a failed write stores nothing.
func (i *serverIdempotency) store(ctx context.Context, tx pgx.Tx, v any) error {
	if i == nil {
		return nil
	}
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	i.response.body = string(body)
	return i.insert(ctx, tx, i.response)
}

// write answers with the stored body on a replay, else with v.
func (i *serverIdempotency) write(w http.ResponseWriter, code int, v any) {
	if i != nil && i.replayed {
		w.Header().Set("Idempotency-Replayed", "true")
		writeObject(w, i.response.status, json.RawMessage(i.response.body))
		return
	}
	writeObject(w, code, v)
}

func (d *DB) sweepIdempotencyKeys(ctx context.Context) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE ctid IN
		(SELECT ctid FROM idempotency_keys WHERE expires_at <= clock_timestamp() LIMIT 1000 FOR UPDATE SKIP LOCKED)`)
	return err
}

// idempotencySweepLoop deletes expired answers even when no keyed write follows: they can hold agentøkt content.
func idempotencySweepLoop(ctx context.Context, db *DB, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := db.sweepIdempotencyKeys(sctx); err != nil {
				slog.Error("idempotency sweep failed", "error", err)
			}
			cancel()
		}
	}
}
