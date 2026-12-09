package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	postTimeout       = 40 * time.Second
	defaultRetryAfter = 5
	maxRetryAfter     = 30
	maxResponseBytes  = 1 << 20
)

type deps struct {
	http    *http.Client
	timeout time.Duration
	sleep   func(time.Duration)
	now     func() time.Time
	// mask writes the ::add-mask:: workflow command for a token.
	mask func(string)
}

type claims struct {
	repositoryID int64
	sha          string
	workflowSHA  string
	workflowRef  string
}

func mintToken(ctx context.Context, d deps, reqURL, reqToken, aud string) (string, claims, error) {
	u, err := url.Parse(reqURL)
	if err != nil {
		return "", claims{}, errors.New("ugyldig ACTIONS_ID_TOKEN_REQUEST_URL")
	}
	q := u.Query()
	q.Set("audience", aud)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", claims{}, err
	}
	req.Header.Set("Authorization", "bearer "+reqToken)
	resp, err := d.http.Do(req) // #nosec G704 -- GitHub token URL set by the runner
	if err != nil {
		return "", claims{}, errors.New("fikk ikke kontakt med GitHub for token")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", claims{}, fmt.Errorf("GitHub svarte HTTP %d på token-forespørselen", resp.StatusCode)
	}
	var body struct {
		Value string `json:"value"`
	}
	if derr := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); derr != nil || body.Value == "" {
		return "", claims{}, errors.New("GitHub ga ikke noe token")
	}
	d.mask(body.Value)
	c, err := decodeClaims(body.Value)
	if err != nil {
		return "", claims{}, err
	}
	return body.Value, c, nil
}

// decodeClaims reads repository_id and sha without verifying the signature.
// The core verifies; a wrong decode only breaks the team's own run.
func decodeClaims(jwt string) (claims, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return claims{}, errors.New("tokenet har feil form")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, errors.New("tokenet har feil form")
	}
	var raw struct {
		RepositoryID string `json:"repository_id"`
		SHA          string `json:"sha"`
		WorkflowSHA  string `json:"job_workflow_sha"`
		WorkflowRef  string `json:"job_workflow_ref"`
	}
	if jerr := json.Unmarshal(b, &raw); jerr != nil {
		return claims{}, errors.New("tokenet har feil form")
	}
	id, err := strconv.ParseInt(raw.RepositoryID, 10, 64)
	if err != nil || id <= 0 || len(raw.SHA) != 40 {
		return claims{}, errors.New("tokenet mangler repository_id eller sha")
	}
	return claims{repositoryID: id, sha: raw.SHA, workflowSHA: raw.WorkflowSHA, workflowRef: raw.WorkflowRef}, nil
}

type applySet struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		RepositoryID int64    `json:"repositoryID"`
		SHA          string   `json:"sha"`
		Objects      []object `json:"objects"`
		Declaration  *object  `json:"declaration,omitempty"`
	} `json:"spec"`
}

func buildBody(c claims, objects []object, decl *object) ([]byte, error) {
	var a applySet
	a.APIVersion = apiVersion
	a.Kind = "ApplySet"
	a.Spec.RepositoryID = c.repositoryID
	a.Spec.SHA = c.sha
	a.Spec.Objects = objects
	a.Spec.Declaration = decl
	if a.Spec.Objects == nil {
		a.Spec.Objects = []object{}
	}
	return json.Marshal(a)
}

// attempt is the outcome of one POST.
type attempt struct {
	resp *response
	// sent is true when the request was written before the error: the apply
	// may have committed, so the outcome is unknown and no retry is allowed.
	sent bool
	err  error
}

type response struct {
	code       int
	body       []byte
	requestID  string
	retryAfter string
}

func post(ctx context.Context, d deps, host, token string, body []byte) attempt {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(i httptrace.WroteRequestInfo) { sent.Store(i.Err == nil) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+applySetPath, bytes.NewReader(body))
	if err != nil {
		return attempt{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.http.Do(req) // #nosec G704 -- host from the fixed cluster table
	if err != nil {
		return attempt{sent: sent.Load(), err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return attempt{sent: true, err: err}
	}
	return attempt{resp: &response{
		code:       resp.StatusCode,
		body:       b,
		requestID:  safeRequestID(resp.Header.Get("X-Request-Id")),
		retryAfter: resp.Header.Get("Retry-After"),
	}}
}

// retryAfterSeconds parses integer seconds or an HTTP-date. Missing or
// unreadable means the default.
func retryAfterSeconds(v string, now time.Time) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return defaultRetryAfter
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return n
	}
	if t, err := http.ParseTime(v); err == nil {
		s := int(t.Sub(now).Seconds() + 0.999)
		if s < 0 {
			return 0
		}
		return s
	}
	return defaultRetryAfter
}

// result is what the renderer gets. lost means the response never arrived
// after the request was sent.
type result struct {
	resp *response
	lost bool
	// unavailable: 503 or connection error, with no retry left or allowed.
	unavailable bool
	waitSeconds int
	tokenErr    error
	// clientErr: the token names another workflow commit than the one this binary was built from.
	clientErr bool
}

// apply mints a token, POSTs and retries at most once, on a 503 or a
// connection error before anything was sent, with a fresh token.
func apply(ctx context.Context, d deps, c cluster, reqURL, reqToken, sha string, objects []object, decl *object) (result, []byte) {
	// Size check before any token: the widest repositoryID and sha the token can carry.
	if b, err := buildBody(claims{repositoryID: math.MaxInt64, sha: strings.Repeat("0", 40)}, objects, decl); err != nil || len(b) > maxBodyBytes {
		return result{resp: &response{code: http.StatusRequestEntityTooLarge}}, nil
	}
	var body []byte
	for try := 0; ; try++ {
		token, cl, err := mintToken(ctx, d, reqURL, reqToken, c.aud)
		if err != nil {
			return result{tokenErr: err}, nil
		}
		if !shaRe.MatchString(builtFrom) || cl.workflowSHA != builtFrom || !strings.HasPrefix(cl.workflowRef, workflowRefPrefix) {
			return result{clientErr: true}, nil
		}
		if cl.sha != sha {
			return result{tokenErr: errors.New("tokenet gjelder en annen commit enn checkouten")}, nil
		}
		b, err := buildBody(cl, objects, decl)
		if err != nil {
			return result{tokenErr: err}, nil
		}
		if len(b) > maxBodyBytes {
			return result{resp: &response{code: http.StatusRequestEntityTooLarge}}, b
		}
		if body != nil && !bytes.Equal(body, b) {
			// The second token named another repo or sha: never send a different request.
			return result{tokenErr: errors.New("det nye tokenet gjelder en annen commit")}, body
		}
		body = b
		a := post(ctx, d, c.host, token, body)
		if a.err != nil && a.sent {
			return result{lost: true}, body
		}
		wait := defaultRetryAfter
		if a.resp != nil {
			if a.resp.code != http.StatusServiceUnavailable {
				return result{resp: a.resp}, body
			}
			wait = retryAfterSeconds(a.resp.retryAfter, d.now())
		}
		if try == 1 || wait > maxRetryAfter {
			return result{resp: a.resp, unavailable: true, waitSeconds: wait}, body
		}
		d.sleep(time.Duration(wait) * time.Second)
	}
}

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// safeRequestID keeps a server-supplied request ID only when it is short and plain, since it is logged and shown.
func safeRequestID(id string) string {
	if requestIDPattern.MatchString(id) {
		return id
	}
	return ""
}
