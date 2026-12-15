package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/model"
)

// Core limits on an ApplySet (owner decision 2026-12-08), enforced again after fleet-ci and the workflow.
const (
	applySetMaxObjects = 50
	applySetMaxObject  = 64 << 10
	// ciRatePerHour is applies and dry runs per binding per hour, across replicas.
	ciRatePerHour = 60
)

// source is where the workflow says an object came from. Stored with the operation, not trusted until #3772.
type source struct {
	Path string `json:"path"`
	Blob string `json:"blob"`
}

type applySetIn struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		RepositoryID int64             `json:"repositoryID"`
		SHA          string            `json:"sha"`
		Declaration  *declaration      `json:"declaration"`
		Objects      []json.RawMessage `json:"objects"`
	} `json:"spec"`
}

type applyObject struct {
	APIVersion string        `json:"apiVersion"`
	Kind       string        `json:"kind"`
	Metadata   ObjectMeta    `json:"metadata"`
	Spec       MCPServerSpec `json:"spec"`
	Source     *source       `json:"source"`

	index int
	sv    model.Server
	hash  string
}

func (o *applyObject) field() string { return fmt.Sprintf("spec.objects[%d]", o.index) }

// strictJSON decodes one JSON value with no unknown field at any level and nothing after it.
func strictJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing content")
	}
	return nil
}

// parseApplySet is design A2: strict decode, the body's ids equal to the token's, the core's limits.
// Messages name the field, never the value.
func parseApplySet(raw []byte, gh *auth.GitHubClaims) (applySetIn, []applyObject, error) {
	var in applySetIn
	if strictJSON(raw, &in) != nil {
		return in, nil, invalid("spec", "the ApplySet has an unknown or malformed field")
	}
	switch {
	case in.APIVersion != apiGroupVersion || in.Kind != "ApplySet":
		return in, nil, invalid("kind", "must be apiVersion %s, kind ApplySet", apiGroupVersion)
	case in.Spec.RepositoryID != gh.RepositoryID:
		return in, nil, invalid("spec.repositoryID", "must be the repository the token was issued for")
	case in.Spec.SHA != gh.SHA:
		return in, nil, invalid("spec.sha", "must be the commit the token was issued for")
	case len(in.Spec.Objects) == 0:
		return in, nil, invalid("spec.objects", "must not be empty; delete objects in /fleet")
	case len(in.Spec.Objects) > applySetMaxObjects:
		return in, nil, invalid("spec.objects", "at most %d objects", applySetMaxObjects)
	}
	objs := make([]applyObject, 0, len(in.Spec.Objects))
	seen := map[[2]string]bool{}
	for i, o := range in.Spec.Objects {
		field := fmt.Sprintf("spec.objects[%d]", i)
		if len(o) > applySetMaxObject {
			return in, nil, invalid(field, "an object is at most 64 KiB")
		}
		var head struct {
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(o, &head)
		switch head.Kind {
		case "MCPServer":
		case bindingKind:
			return in, nil, invalid(field+".kind", "RepositoryBinding is the declaration, never an object")
		default:
			return in, nil, invalid(field+".kind", "this kind is not supported yet")
		}
		ob := applyObject{index: i}
		if strictJSON(o, &ob) != nil || ob.APIVersion != apiGroupVersion {
			return in, nil, invalid(field, "has an unknown or malformed field")
		}
		key := [2]string{ob.Metadata.Namespace, ob.Metadata.Name}
		if seen[key] {
			return in, nil, invalid(field+".metadata", "the same object twice")
		}
		seen[key] = true
		objs = append(objs, ob)
	}
	slices.SortFunc(objs, func(a, b applyObject) int { return strings.Compare(a.Metadata.Name, b.Metadata.Name) })
	return in, objs, nil
}

// validateApplyObject is design A6: the binding's namespace, then the PUT validator and the content hash.
func (s *server) validateApplyObject(b bindingRow, o *applyObject) error {
	if o.Metadata.Namespace != b.Metadata.Namespace {
		return auth.Deny("namespace", stErr(http.StatusForbidden, ReasonNamespaceMismatch, "%s: every object must be in the binding's namespace", o.field()))
	}
	// The same 422 as PUT. CI never writes labels or annotations, but a set PUT would refuse is refused here too.
	if !dnsLabelRegex.MatchString(o.Metadata.Name) {
		return invalid("metadata.name", "must be a lowercase DNS label")
	}
	if err := validateMeta(o.Metadata); err != nil {
		return err
	}
	spec, sv, err := validateServerSpec(s.cluster, s.operatorTeam, o.Metadata.Namespace, o.Metadata.Name, o.Spec, true)
	if err != nil {
		return err
	}
	hashes, err := canon.Hashes(spec)
	if err != nil {
		return err
	}
	o.Spec, o.sv, o.hash = spec, sv, hashes[0]
	return nil
}

// ciKillSwitch refuses while the global or the ci switch is on. A failed read is an error, never "off".
func (d *DB) ciKillSwitch(ctx context.Context) error { return ciKillSwitchIn(ctx, d.pool) }

func ciKillSwitchIn(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) error {
	var on bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_kill_switches WHERE scope IN ('global', 'ci'))`).Scan(&on); err != nil {
		return err
	}
	if on {
		return stErr(http.StatusServiceUnavailable, ReasonKillSwitchOn, "fleet deploy is paused")
	}
	return nil
}

// ciRate counts one request for the binding in the current hour, in its own transaction so a refused apply
// still counts, and prunes old windows. Previews count in their own bucket per binding, so pull requests
// cannot use up the apply quota. It counts only after the kill switch, read under the shared lock,
// is off. Over the limit: 429 and the time left in the window.
func (d *DB) ciRate(ctx context.Context, uid string, preview bool) (time.Duration, error) {
	var count int
	var left time.Duration
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if err := startApplyTx(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return busy(err)
		}
		if err := ciKillSwitchIn(ctx, tx); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `WITH pruned AS (DELETE FROM ci_rate WHERE window_start < date_trunc('hour', now()) - interval '1 hour')
		INSERT INTO ci_rate (binding_uid, window_start, count) VALUES (CASE WHEN $2 THEN md5('preview:' || $1::text)::uuid ELSE $1::text::uuid END, date_trunc('hour', now()), 1)
		ON CONFLICT (binding_uid, window_start) DO UPDATE SET count = ci_rate.count + 1
		RETURNING count, date_trunc('hour', now()) + interval '1 hour' - now()`, uid, preview).Scan(&count, &left)
	})
	if err != nil {
		return 0, err
	}
	if count > ciRatePerHour {
		return left, stErr(http.StatusTooManyRequests, ReasonRateLimited, "too many applies for this repository binding this hour")
	}
	return 0, nil
}

type applyResultOut struct {
	Kind        string `json:"kind"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Result      string `json:"result"`
	Generation  int    `json:"generation"`
	ContentHash string `json:"contentHash"`
}

type applySetOut struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Status     struct {
		Results  []applyResultOut `json:"results"`
		Drift    []driftOut       `json:"drift"`
		Replayed bool             `json:"replayed"`
	} `json:"status"`
}

// driftOut is one status.drift[] entry (contract §4): Missing is in the repo but not live in fleet, Changed is
// live in fleet with other content than the repo, Extra is in fleet but no longer in the repo.
type driftOut struct {
	APIVersion      string  `json:"apiVersion"`
	Kind            string  `json:"kind"`
	Namespace       string  `json:"namespace"`
	Name            string  `json:"name"`
	Type            string  `json:"type"`
	LiveGeneration  *int    `json:"liveGeneration,omitempty"`
	LiveContentHash *string `json:"liveContentHash,omitempty"`
}

type publishedNotice struct {
	ns, name string
	changed  []string
}

type applyOutcome struct {
	code      int
	body      []byte
	replayed  bool
	published []publishedNotice
}

// applyObjects is design phase B: one transaction for the whole set. The advisory lock on (binding, sha)
// comes before the binding lock, the replay check after it; every server row is locked, sorted, before
// submitServerTx can take the route lock.
// workflowOK re-checks the token's workflow SHA against the allow-list before a stored result is returned.
func (d *DB) applyObjects(ctx context.Context, c caller, platform string, gh *auth.GitHubClaims, uid, bodyHash string, decl *declaration, objs []applyObject,
	requestID string, workflowOK func() bool) (applyOutcome, error) {
	var out applyOutcome
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		out = applyOutcome{}
		if err := startApplyTx(ctx, tx); err != nil {
			return err
		}
		// Shared kill-switch lock first (lock order as for jobs): an engage waits for this apply, and an apply
		// that waited for an engage sees the switch on.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return busy(err)
		}
		if err := ciKillSwitchIn(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "applyset:"+uid+":"+gh.SHA); err != nil {
			return busy(err)
		}
		b, err := lockBindingForApply(ctx, tx, gh, uid)
		if err != nil {
			return err
		}
		var storedHash string
		var storedCode int
		var stored []byte
		err = tx.QueryRow(ctx, `SELECT body_hash, code, response FROM applyset_operations WHERE binding_uid = $1::uuid AND sha = $2`,
			uid, gh.SHA).Scan(&storedHash, &storedCode, &stored)
		switch {
		case err == nil && storedHash != bodyHash:
			return conflict("spec", ReasonOperationConflict, "this commit was applied with a different body")
		case err == nil && !workflowOK():
			return auth.Deny("workflow_sha", auth.ErrWorkflowNotAllowed)
		case err == nil:
			var o applySetOut
			if err = json.Unmarshal(stored, &o); err != nil {
				return err
			}
			o.Status.Replayed = true
			out.code, out.replayed = storedCode, true
			out.body, err = json.Marshal(o)
			return err
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if err = verifyDeclaration(ctx, tx, c, gh, b, requestID); err != nil {
			return err
		}
		var last time.Time
		err = tx.QueryRow(ctx, `SELECT last_iat FROM binding_apply_state WHERE binding_uid = $1::uuid`, uid).Scan(&last)
		if err == nil && !gh.IssuedAt.After(last) {
			return stErr(http.StatusConflict, ReasonStaleRun, "a newer run has already applied; run the workflow again for the newest commit")
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		cands, err := extraCandidates(ctx, tx, uid, objs)
		if err != nil {
			return err
		}
		rows := make([]serverRow, len(objs))
		created := make([]bool, len(objs))
		// Every row this apply reads under lock, the objects and the deletion candidates, locked in one pass
		// sorted by name (one namespace), before submitServerTx can take the route lock.
		for i, j := 0, 0; i < len(objs) || j < len(cands); {
			if j == len(cands) || i < len(objs) && objs[i].sv.Name < cands[j].name {
				o := objs[i]
				tag, ierr := tx.Exec(ctx, `INSERT INTO servers (namespace, name, status, labels, annotations) VALUES ($1, $2, 'draft', '{}', '{}') ON CONFLICT DO NOTHING`,
					o.sv.Namespace, o.sv.Name)
				if ierr != nil {
					return busy(ierr)
				}
				created[i] = tag.RowsAffected() == 1
				if rows[i], err = lockServerRow(ctx, tx, o.sv.Namespace, o.sv.Name); err != nil {
					return busy(err)
				}
				i++
				continue
			}
			row, lerr := lockServerRow(ctx, tx, cands[j].ns, cands[j].name)
			switch {
			case errors.Is(lerr, errV1NotFound):
			case lerr != nil:
				return busy(lerr)
			default:
				cands[j].row = &row
			}
			j++
		}
		var causes []Cause
		for i, o := range objs {
			if created[i] {
				continue
			}
			reason, gerr := expectedState(ctx, tx, uid, rows[i], o.hash)
			if gerr != nil {
				return gerr
			}
			if reason != "" {
				causes = append(causes, Cause{Field: o.field(), Reason: reason, Message: outsideGitText[reason]})
			}
		}
		if causes != nil {
			return &statusError{code: http.StatusConflict, reason: ReasonConflict, msg: "an object was changed outside Git; nothing was applied", causes: causes}
		}
		var res applySetOut
		res.APIVersion, res.Kind = apiGroupVersion, "ApplySet"
		res.Status.Results, res.Status.Drift = []applyResultOut{}, []driftOut{}
		code := http.StatusOK
		var counts = map[string]int{}
		for i, o := range objs {
			// CI never manages labels or annotations: the row keeps what /fleet set.
			m := o.Metadata
			m.Labels, m.Annotations = nil, nil
			if jerr := errors.Join(json.Unmarshal([]byte(rows[i].Labels), &m.Labels), json.Unmarshal([]byte(rows[i].Annots), &m.Annotations)); jerr != nil {
				return jerr
			}
			r, serr := submitServerTx(ctx, tx, d.Cluster, platform, c, rows[i], m, o.Spec, o.sv, created[i])
			if serr != nil {
				return ciSafe(serr)
			}
			if serr = recordObject(ctx, tx, uid, o.sv.Namespace, o.sv.Name, created[i]); serr != nil {
				return serr
			}
			invalidated, serr := invalidateProposals(ctx, tx, c, rows[i])
			if serr != nil {
				return serr
			}
			if invalidated {
				code = http.StatusCreated
			}
			if r.Outcome == outcomeAwaitingApproval {
				d := driftOut{APIVersion: apiGroupVersion, Kind: "MCPServer", Namespace: o.sv.Namespace, Name: o.sv.Name, Type: "Missing"}
				if serr = tx.QueryRow(ctx, `SELECT s.published_version, v.spec_hash FROM servers s LEFT JOIN server_versions v
					ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version WHERE s.namespace = $1 AND s.name = $2`,
					o.sv.Namespace, o.sv.Name).Scan(&d.LiveGeneration, &d.LiveContentHash); serr != nil {
					return serr
				}
				if d.LiveGeneration != nil {
					d.Type = "Changed"
				}
				res.Status.Drift = append(res.Status.Drift, d)
			}
			if r.Stored {
				code = http.StatusCreated
			}
			if r.Outcome == outcomePublished {
				out.published = append(out.published, publishedNotice{o.sv.Namespace, o.sv.Name, r.Changed})
			}
			counts[r.Outcome]++
			res.Status.Results = append(res.Status.Results, applyResultOut{Kind: "MCPServer", Namespace: o.sv.Namespace, Name: o.sv.Name,
				Result: resultOf(r.Outcome), Generation: r.Generation, ContentHash: r.ContentHash})
		}
		extra, proposed, err := proposeDeletions(ctx, tx, c, uid, gh.SHA, cands)
		if err != nil {
			return err
		}
		if proposed {
			code = http.StatusCreated
		}
		res.Status.Drift = append(res.Status.Drift, extra...)
		if _, err = tx.Exec(ctx, `INSERT INTO binding_apply_state (binding_uid, last_sha, last_iat) VALUES ($1::uuid, $2, $3)
			ON CONFLICT (binding_uid) DO UPDATE SET last_sha = $2, last_iat = $3, updated_at = now()`, uid, gh.SHA, gh.IssuedAt); err != nil {
			return err
		}
		// Unverified until #3772.
		sources := []any{map[string]any{"kind": bindingKind, "namespace": decl.Metadata.Namespace, "name": decl.Metadata.Name, "source": decl.Source}}
		for _, o := range objs {
			sources = append(sources, map[string]any{"kind": "MCPServer", "namespace": o.sv.Namespace, "name": o.sv.Name, "source": o.Source})
		}
		if out.body, err = json.Marshal(res); err != nil {
			return err
		}
		out.code = code
		if _, err = tx.Exec(ctx, `INSERT INTO applyset_operations (binding_uid, sha, body_hash, code, response, sources) VALUES ($1::uuid, $2, $3, $4, $5::jsonb, $6::jsonb)`,
			uid, gh.SHA, bodyHash, code, string(out.body), jsonText(sources)); err != nil {
			return err
		}
		g := int(b.Metadata.Generation)
		return auditV1(ctx, tx, c, "applyset_applied", bindingKind, b.Metadata.Namespace, b.Metadata.Name, &g,
			map[string]any{"objects": len(objs), "outcomes": counts})
	})
	if err != nil {
		out.published = nil
	}
	return out, err
}

// The pull_request answer is this allowlist and nothing else (owner decision): no generation, drift, live hash
// or server prose. contentHash is the repo's.
type previewResultOut struct {
	Kind        string `json:"kind"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Result      string `json:"result"`
	ContentHash string `json:"contentHash"`
	// From DecideWrite after the write: today only Operator (team copilot) for an MCPServer.
	RequiresApproval bool     `json:"requiresApproval"`
	Approvals        []string `json:"approvals"`
}

type previewCause struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type previewStatus struct {
	// nil only before verification: the answer is then validation only.
	Results *[]previewResultOut `json:"results,omitempty"`
	Causes  []previewCause      `json:"causes"`
}

type previewOut struct {
	APIVersion string        `json:"apiVersion"`
	Kind       string        `json:"kind"`
	Status     previewStatus `json:"status"`
}

// previewTxHook runs first in the preview transaction; tests use it to look inside.
var previewTxHook func(context.Context, pgx.Tx) error

// previewApply is the dry run against a verified binding (#3818). It runs the apply's own write path,
// submitServerTx, in a rollbackOnly transaction (the same one as ?dryRun=All) that is always rolled back, so
// the verdict and DecideWrite's approval answer come from the real write. The binding is re-checked (same
// uid, the token's repository and owner, approved, verified, not revoked), then per object, in a savepoint,
// the expected-state guard and the submit. An object the apply would refuse is a cause with its reason only,
// never a live value.
func (d *DB) previewApply(ctx context.Context, c caller, platform string, gh *auth.GitHubClaims, uid string, objs []applyObject) (previewOut, error) {
	out := previewOut{APIVersion: apiGroupVersion, Kind: "ApplySet", Status: previewStatus{Causes: []previewCause{}}}
	results := []previewResultOut{}
	ctx = context.WithValue(ctx, dryRunKey{}, true)
	err := func() error {
		t, err := d.pool.Begin(ctx)
		if err != nil {
			return err
		}
		tx := rollbackOnly{t}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if err = startApplyTx(ctx, tx); err != nil {
			return err
		}
		if previewTxHook != nil {
			if err = previewTxHook(ctx, tx); err != nil {
				return err
			}
		}
		// FOR SHARE before the server rows, the apply's lock order: a revocation that commits while the
		// preview waits is seen on the locked row.
		b, err := scanBindingRow(tx.QueryRow(ctx, `SELECT `+repoBindingCols+` FROM repository_bindings WHERE uid = $1::uuid FOR SHARE`, uid))
		if errors.Is(err, errV1NotFound) || err == nil && (b.Spec.RepositoryID != gh.RepositoryID ||
			b.Spec.RepositoryOwnerID != gh.RepositoryOwnerID || !bindingLive(b) || b.Status.DeclarationVerifiedAt == nil) {
			return stErr(http.StatusForbidden, ReasonForbidden, "the repository binding is no longer approved")
		}
		if err != nil {
			return err
		}
		// Every server row locked, sorted by name, before the first submit can take the routes lock, as in
		// applyObjects; the rows are re-read in each savepoint.
		created := make([]bool, len(objs))
		for i, o := range objs {
			tag, err := tx.Exec(ctx, `INSERT INTO servers (namespace, name, status, labels, annotations) VALUES ($1, $2, 'draft', '{}', '{}') ON CONFLICT DO NOTHING`,
				o.sv.Namespace, o.sv.Name)
			if err != nil {
				return err
			}
			created[i] = tag.RowsAffected() == 1
			if _, err = lockServerRow(ctx, tx, o.sv.Namespace, o.sv.Name); err != nil {
				return err
			}
		}
		for i, o := range objs {
			sp, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			r, reason, err := previewObject(ctx, sp, d.Cluster, platform, c, uid, o, created[i])
			if err != nil || reason != "" {
				if rerr := sp.Rollback(ctx); rerr != nil {
					return errors.Join(err, rerr)
				}
				if err != nil {
					return err
				}
				out.Status.Causes = append(out.Status.Causes, previewCause{Field: o.field(), Reason: reason})
				continue
			}
			// Releases the savepoint only; the transaction itself is rolled back.
			if err = sp.Commit(ctx); err != nil {
				return err
			}
			results = append(results, r)
		}
		return nil
	}()
	if err != nil {
		// Any lock timeout in the preview, the routes lock included, is 503: retry.
		return out, busy(err)
	}
	out.Status.Results = &results
	return out, nil
}

// previewObject is one object of the apply on tx, its row already locked: the expected-state guard,
// submitServerTx, then DecideWrite on what it left. A refusal the apply would answer 4xx to is a reason.
func previewObject(ctx context.Context, tx pgx.Tx, cluster, platform string, c caller, uid string, o applyObject, created bool) (previewResultOut, string, error) {
	var res previewResultOut
	row, err := lockServerRow(ctx, tx, o.sv.Namespace, o.sv.Name)
	if err != nil {
		return res, "", err
	}
	if !created {
		reason, gerr := expectedState(ctx, tx, uid, row, o.hash)
		if gerr != nil || reason != "" {
			return res, reason, gerr
		}
	}
	m := o.Metadata
	m.Labels, m.Annotations = nil, nil
	if err = errors.Join(json.Unmarshal([]byte(row.Labels), &m.Labels), json.Unmarshal([]byte(row.Annots), &m.Annotations)); err != nil {
		return res, "", err
	}
	r, err := submitServerTx(ctx, tx, cluster, platform, c, row, m, o.Spec, o.sv, created)
	if err != nil {
		code, reason := 0, ""
		if se, ok := errors.AsType[*statusError](ciSafe(err)); ok {
			code, reason = se.code, se.reason
		} else if ae, ok := errors.AsType[*apiError](err); ok {
			code, reason = ae.code, ae.reason
		}
		if code < 400 || code >= 500 {
			return res, "", err
		}
		return res, reason, nil
	}
	dec, err := DecideWrite(ctx, tx, "mcpservers", o.sv.Namespace, o.sv.Name)
	if err != nil {
		return res, "", err
	}
	approvals := dec.Approvals
	if approvals == nil {
		approvals = []string{}
	}
	return previewResultOut{Kind: "MCPServer", Namespace: o.sv.Namespace, Name: o.sv.Name, Result: resultOf(r.Outcome), ContentHash: r.ContentHash,
		RequiresApproval: dec.RequiresApproval, Approvals: approvals}, "", nil
}

// busy turns a lock timeout into 503: the caller retries with a fresh token.
func busy(err error) error {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "55P03" {
		return stErr(http.StatusServiceUnavailable, ReasonServiceUnavailable, "a server or the repository binding is busy; retry with a fresh token")
	}
	return err
}

var outsideGitText = map[string]string{
	ReasonPersonDraftPending: "En person har en endring som venter på godkjenning i /fleet. Godkjenn eller forkast den først.",
	ReasonExistsOutsideGit:   "Slett den i /fleet eller gi den nytt navn i repoet.",
	ReasonChangedOutsideGit:  "Gjør repoet likt /fleet, eller angre endringen i /fleet.",
}

// expectedState is the expected-state guard on a locked row this transaction did not create. No row for this binding:
// ExistsOutsideGit (never adopted), checked first. A live pending draft from a person with other content: PersonDraftPending. Revoked, or
// uid, published or pending pointer or live content hash unlike what the last apply left (a /fleet edit,
// rollback or recreate; a NULL hash from before the hash existed is not compared):
// ChangedOutsideGit, unless the content equals what is published (recovery; the state is then recorded).
// Approval of this binding's pending generation since then is expected.
func expectedState(ctx context.Context, tx pgx.Tx, uid string, row serverRow, hash string) (string, error) {
	now, err := txNow(ctx, tx)
	if err != nil {
		return "", err
	}
	var objUID, liveContent string
	var content *string
	var pub, pend *int
	err = tx.QueryRow(ctx, `SELECT bo.object_uid::text, bo.published_generation, bo.pending_generation, bo.content_hash,
		`+liveContentSQL+` FROM binding_objects bo JOIN servers s ON s.namespace = bo.namespace AND s.name = bo.name
		WHERE bo.binding_uid = $1::uuid AND bo.kind = 'MCPServer' AND bo.namespace = $2 AND bo.name = $3`, uid, row.NS, row.Name).
		Scan(&objUID, &pub, &pend, &content, &liveContent)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReasonExistsOutsideGit, nil
	}
	if err != nil {
		return "", err
	}
	if row.Pending != nil {
		var h *string
		var origin string
		var at time.Time
		if err = tx.QueryRow(ctx, `SELECT spec_hash, origin, created_at FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $3`,
			row.NS, row.Name, *row.Pending).Scan(&h, &origin, &at); err != nil {
			return "", err
		}
		if now.Before(at.Add(pendingValidity)) && origin == originPerson && deref(h) != hash {
			return ReasonPersonDraftPending, nil
		}
	}
	if row.Status == "revoked" {
		return ReasonChangedOutsideGit, nil
	}
	same := func(a, b *int) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
	approved := pend != nil && same(row.Published, pend) && row.Pending == nil
	if objUID == row.UID && (same(row.Published, pub) && same(row.Pending, pend) || approved) && (content == nil || *content == liveContent) {
		return "", nil
	}
	var published *string
	if row.Published != nil {
		if err = tx.QueryRow(ctx, `SELECT spec_hash FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $3`,
			row.NS, row.Name, *row.Published).Scan(&published); err != nil {
			return "", err
		}
	}
	// Recovery only on the same object: a server recreated in /fleet is never taken over, even with equal content.
	if objUID == row.UID && published != nil && *published == hash {
		return "", nil
	}
	return ReasonChangedOutsideGit, nil
}

// liveContentSQL is the spec hash of servers row s's live generation (pending, else published), the same in
// recordObject and expectedState. Unknown is the empty string, never equal to a stored hash.
const liveContentSQL = `COALESCE((SELECT v.spec_hash FROM server_versions v WHERE v.namespace = s.namespace AND v.name = s.name
	AND v.version = COALESCE(s.pending_version, s.published_version)), '')`

// recordObject stores the row as this apply left it: the expected state of the next apply.
func recordObject(ctx context.Context, tx pgx.Tx, uid, ns, name string, created bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO binding_objects (binding_uid, kind, namespace, name, object_uid, published_generation, pending_generation,
		content_hash, created_by_binding)
		SELECT $1::uuid, 'MCPServer', s.namespace, s.name, s.uid, s.published_version, s.pending_version, `+liveContentSQL+`, $4
		FROM servers s WHERE s.namespace = $2 AND s.name = $3
		ON CONFLICT (binding_uid, kind, namespace, name) DO UPDATE SET object_uid = EXCLUDED.object_uid,
			published_generation = EXCLUDED.published_generation, pending_generation = EXCLUDED.pending_generation,
			content_hash = EXCLUDED.content_hash, updated_at = now()`,
		uid, ns, name, created)
	return err
}

// invalidateProposals voids the open deletion proposal for an object an apply has again (decision 4).
func invalidateProposals(ctx context.Context, tx pgx.Tx, c caller, row serverRow) (bool, error) {
	var gen int
	err := tx.QueryRow(ctx, `UPDATE deletion_proposals SET invalidated_at = now() WHERE object_uid = $1::uuid AND invalidated_at IS NULL
		RETURNING observed_generation`, row.UID).Scan(&gen)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, auditV1(ctx, tx, c, "deletion_proposal_invalidated", "MCPServer", row.NS, row.Name, &gen, map[string]any{"origin": originCI})
}

type extraCandidate struct {
	ns, name, objUID string
	row              *serverRow // locked; nil when the server is gone
}

// extraCandidates reads, before any lock, the objects this binding created that the apply no longer has,
// sorted by name in byte order (COLLATE "C"), the order Go compares in. proposeDeletions decides on them only after they are locked.
func extraCandidates(ctx context.Context, tx pgx.Tx, uid string, objs []applyObject) ([]extraCandidate, error) {
	present := make([]string, len(objs))
	for i, o := range objs {
		present[i] = o.sv.Namespace + "/" + o.sv.Name
	}
	rows, err := tx.Query(ctx, `SELECT namespace, name, object_uid::text FROM binding_objects
		WHERE binding_uid = $1::uuid AND kind = 'MCPServer' AND created_by_binding AND NOT (namespace || '/' || name = ANY($2))
		ORDER BY name COLLATE "C"`, uid, present)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (extraCandidate, error) {
		var e extraCandidate
		return e, r.Scan(&e.ns, &e.name, &e.objUID)
	})
}

// proposeDeletions is decision 4 on the locked candidates: still the same object (uid), not revoked, with a
// live generation (pending, else published), and its latest generation from this binding through CI. Each
// gets one open deletion proposal on its uid and live generation. A server made or last changed in /fleet is
// never proposed; one recreated under the same name has another uid.
func proposeDeletions(ctx context.Context, tx pgx.Tx, c caller, uid, sha string, cands []extraCandidate) ([]driftOut, bool, error) {
	out, proposed := []driftOut{}, false
	for _, e := range cands {
		r := e.row
		if r == nil || r.UID != e.objUID || r.Status == "revoked" {
			continue
		}
		live := r.Pending
		if live == nil {
			live = r.Published
		}
		if live == nil {
			continue
		}
		var origin string
		var by *string
		// Its own statement after the lock: the locking statement's snapshot predates the wait, so a generation
		// committed meanwhile would be missed.
		err := tx.QueryRow(ctx, `SELECT origin, binding_uid::text FROM server_versions WHERE namespace = $1 AND name = $2
			ORDER BY version DESC LIMIT 1`, r.NS, r.Name).Scan(&origin, &by)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if origin != originCI || by == nil || *by != uid {
			continue
		}
		tag, err := tx.Exec(ctx, `INSERT INTO deletion_proposals (object_uid, observed_generation, binding_uid, kind, namespace, name, sha)
			VALUES ($1::uuid, $2, $3::uuid, 'MCPServer', $4, $5, $6) ON CONFLICT (object_uid) WHERE invalidated_at IS NULL DO NOTHING`,
			r.UID, *live, uid, r.NS, r.Name, sha)
		if err != nil {
			return nil, false, err
		}
		if tag.RowsAffected() == 1 {
			proposed = true
			if err = auditV1(ctx, tx, c, "deletion_proposed", "MCPServer", r.NS, r.Name, live, map[string]any{"origin": originCI}); err != nil {
				return nil, false, err
			}
		}
		// liveGeneration is what serves in fleet: omitted when nothing is published.
		out = append(out, driftOut{APIVersion: apiGroupVersion, Kind: "MCPServer", Namespace: r.NS, Name: r.Name, Type: "Extra", LiveGeneration: r.Published})
	}
	return out, proposed, nil
}

// ciSafe gives fleet-wide refusals from the shared submit path a fixed text: their message can name another
// team's server. Only the constant reason is logged, never the message.
func ciSafe(err error) error {
	code, reason := 0, ""
	if se, ok := errors.AsType[*statusError](err); ok {
		code, reason = se.code, se.reason
	} else if ae, ok := errors.AsType[*apiError](err); ok {
		// routesFit (snapshot.go) refuses with apiError.
		code, reason = ae.code, ae.reason
	}
	switch reason {
	case ReasonInvalidSnapshot:
		slog.Warn("applyset refused by a fleet-wide check", "reason", ReasonInvalidSnapshot)
	case ReasonOverSnapshotBudget:
		slog.Warn("applyset refused by a fleet-wide check", "reason", ReasonOverSnapshotBudget)
	default:
		return err
	}
	return stErr(code, reason, "the change does not fit the fleet's route table or budget; ask the platform team")
}

// resultOf maps an outcome to the contract's results: a labels-only change is unchanged content.
func resultOf(outcome string) string {
	if outcome == outcomeMetadataUpdated {
		return outcomeUnchanged
	}
	return outcome
}
