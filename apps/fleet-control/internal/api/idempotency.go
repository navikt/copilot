package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

const idempotencyHeader = "Idempotency-Key"

var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)

// Postgres errors can include the primary key in their details.
var errIdempotencyDB = errors.New("idempotency store unavailable")

type serverIdempotency struct {
	scope    [5]string
	bodyHash string
	response idempotencyResponse
	replayed bool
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

func readIdempotency(w http.ResponseWriter, r *http.Request, c caller, status int) (*serverIdempotency, error) {
	keys, present := r.Header[idempotencyHeader]
	if !present {
		return nil, nil
	}
	if len(keys) != 1 || !idempotencyKeyPattern.MatchString(keys[0]) {
		return nil, badIdempotencyKey("Idempotency-Key must have one value of 1 to 128 characters from A-Z, a-z, 0-9, or ._~-")
	}
	body, err := readBody(w, r)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if decodeErr := dec.Decode(&value); decodeErr != nil {
		return nil, refuse(http.StatusBadRequest, ReasonBadRequest, "invalid body: %v", decodeErr)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(canonical)
	request, _ := r.Context().Value(apisRequestKey{}).(apisRequest)
	return &serverIdempotency{
		scope: [5]string{request.environment, c.Oid, r.Method, r.URL.Path, keys[0]}, bodyHash: hex.EncodeToString(hash[:]),
		response: idempotencyResponse{status: status},
	}, nil
}

func (i *serverIdempotency) lock(ctx context.Context, tx pgx.Tx) error {
	// PostgreSQL text cannot contain NUL separators.
	scope := hex.EncodeToString([]byte(strings.Join(i.scope[:], "\x00")))
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, scope); err != nil {
		return errIdempotencyDB
	}
	return nil
}

const idempotencyScope = `environment = $1 AND actor_oid = $2::uuid AND method = $3 AND path = $4 AND key = $5`

func (i *serverIdempotency) lookup(ctx context.Context, tx pgx.Tx) (bool, error) {
	args := []any{i.scope[0], i.scope[1], i.scope[2], i.scope[3], i.scope[4]}
	var hash string
	var live bool
	var response idempotencyResponse
	err := tx.QueryRow(ctx, `SELECT body_hash, status, response, etag, expires_at > now() FROM idempotency_keys WHERE `+idempotencyScope, args...).
		Scan(&hash, &response.status, &response.body, &response.etag, &live)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, errIdempotencyDB
	case !live:
		if _, err := tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE `+idempotencyScope, args...); err != nil {
			return false, errIdempotencyDB
		}
		return false, nil
	case hash != i.bodyHash:
		return false, badIdempotencyKey("Idempotency-Key was already used with a different request body")
	}
	i.response = response
	return true, nil
}

func (i *serverIdempotency) insert(ctx context.Context, tx pgx.Tx, response idempotencyResponse) error {
	query := `INSERT INTO idempotency_keys (environment, actor_oid, method, path, key, body_hash, status, response, etag)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9)`
	if response.status >= 400 {
		query += ` ON CONFLICT DO NOTHING`
	}
	if _, err := tx.Exec(ctx, query, i.scope[0], i.scope[1], i.scope[2], i.scope[3], i.scope[4], i.bodyHash,
		response.status, response.body, response.etag); err != nil {
		return errIdempotencyDB
	}
	// Another scope may already be replacing an expired row.
	if _, err := tx.Exec(ctx, `DELETE FROM idempotency_keys WHERE ctid IN
		(SELECT ctid FROM idempotency_keys WHERE expires_at <= now() FOR UPDATE SKIP LOCKED)`); err != nil {
		return errIdempotencyDB
	}
	return nil
}

var beforeIdempotencyInsert func() error

func (d *DB) submitIdempotent(ctx context.Context, i *serverIdempotency, ns, name string, write func(pgx.Tx) error) error {
	var failure *statusError
	run := func(useResult func(pgx.Tx) error) error {
		return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
			if err := i.lock(ctx, tx); err != nil {
				return err
			}
			found, err := i.lookup(ctx, tx)
			if found || err != nil {
				i.replayed = found
				return err
			}
			return useResult(tx)
		})
	}
	err := run(func(tx pgx.Tx) error {
		if err := write(tx); err != nil {
			if se, ok := errors.AsType[*statusError](err); ok && (se.code == http.StatusConflict || se.code == http.StatusUnprocessableEntity) {
				failure = se
			}
			return err
		}
		obj, err := serverObject(ctx, tx, ns, name)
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
		return i.insert(ctx, tx, i.response)
	})
	if failure != nil {
		// The resource transaction rolled back. Another caller may have won the key since then.
		err = run(func(tx pgx.Tx) error {
			body, marshalErr := json.Marshal(idempotencyFailure{failure.reason, failure.msg, failure.causes})
			if marshalErr != nil {
				return marshalErr
			}
			return i.insert(ctx, tx, idempotencyResponse{status: failure.code, body: string(body)})
		})
		if err == nil && !i.replayed {
			return failure
		}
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
