package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
		return stErr(http.StatusForbidden, ReasonNamespaceMismatch, "%s: every object must be in the binding's namespace", o.field())
	}
	spec, sv, err := validateServerSpec(s.cluster, s.operatorTeam, o.Metadata.Namespace, o.Metadata.Name, o.Spec)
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

// ciKillSwitch refuses while the global switch is on. shortcut: scope ci comes with #3601; until then only
// global stops CI. A failed read is an error, never "off".
func (d *DB) ciKillSwitch(ctx context.Context) error {
	var on bool
	if err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_kill_switches WHERE scope IN ('global', 'ci'))`).Scan(&on); err != nil {
		return err
	}
	if on {
		return stErr(http.StatusServiceUnavailable, ReasonKillSwitchOn, "fleet deploy is paused")
	}
	return nil
}

// ciRate counts one request for the binding in the current hour, outside any apply transaction, and prunes
// old windows. Over the limit: 429 and the time left in the window.
func (d *DB) ciRate(ctx context.Context, uid string) (time.Duration, error) {
	var count int
	var left time.Duration
	err := d.pool.QueryRow(ctx, `WITH pruned AS (DELETE FROM ci_rate WHERE window_start < date_trunc('hour', now()) - interval '1 hour')
		INSERT INTO ci_rate (binding_uid, window_start, count) VALUES ($1::uuid, date_trunc('hour', now()), 1)
		ON CONFLICT (binding_uid, window_start) DO UPDATE SET count = ci_rate.count + 1
		RETURNING count, date_trunc('hour', now()) + interval '1 hour' - now()`, uid).Scan(&count, &left)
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
		Drift    []any            `json:"drift"`
		Replayed bool             `json:"replayed"`
	} `json:"status"`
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
func (d *DB) applyObjects(ctx context.Context, c caller, gh *auth.GitHubClaims, uid, bodyHash string, objs []applyObject,
	requestID string, dev bool) (applyOutcome, error) {
	var out applyOutcome
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		out = applyOutcome{}
		if err := startApplyTx(ctx, tx); err != nil {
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
		rows := make([]serverRow, len(objs))
		created := make([]bool, len(objs))
		for i, o := range objs {
			tag, ierr := tx.Exec(ctx, `INSERT INTO servers (namespace, name, status, labels, annotations) VALUES ($1, $2, 'draft', $3::jsonb, $4::jsonb) ON CONFLICT DO NOTHING`,
				o.sv.Namespace, o.sv.Name, jsonText(o.Metadata.Labels), jsonText(o.Metadata.Annotations))
			if ierr != nil {
				return busy(ierr)
			}
			created[i] = tag.RowsAffected() == 1
			if rows[i], err = lockServerRow(ctx, tx, o.sv.Namespace, o.sv.Name); err != nil {
				return busy(err)
			}
		}
		var causes []Cause
		for i, o := range objs {
			if created[i] {
				continue
			}
			reason, gerr := outsideGit(ctx, tx, uid, rows[i], o.hash)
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
		res.Status.Results, res.Status.Drift = []applyResultOut{}, []any{}
		code := http.StatusOK
		var counts = map[string]int{}
		for i, o := range objs {
			r, serr := submitServerTx(ctx, tx, c, rows[i], o.Metadata, o.Spec, o.sv, created[i], dev)
			if serr != nil {
				return serr
			}
			if r.Outcome != outcomeUnchanged {
				code = http.StatusCreated
			}
			if r.Outcome == outcomePublished {
				out.published = append(out.published, publishedNotice{o.sv.Namespace, o.sv.Name, r.Changed})
			}
			counts[r.Outcome]++
			res.Status.Results = append(res.Status.Results, applyResultOut{Kind: "MCPServer", Namespace: o.sv.Namespace, Name: o.sv.Name,
				Result: resultOf(r.Outcome), Generation: r.Generation, ContentHash: r.ContentHash})
		}
		if _, err = tx.Exec(ctx, `INSERT INTO binding_apply_state (binding_uid, last_sha, last_iat) VALUES ($1::uuid, $2, $3)
			ON CONFLICT (binding_uid) DO UPDATE SET last_sha = $2, last_iat = $3, updated_at = now()`, uid, gh.SHA, gh.IssuedAt); err != nil {
			return err
		}
		sources := make([]any, len(objs))
		for i, o := range objs {
			sources[i] = map[string]any{"kind": "MCPServer", "namespace": o.sv.Namespace, "name": o.sv.Name, "source": o.Source}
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

// outsideGit is the expected-state guard on a locked row this transaction did not create. A live pending
// draft from a person with other content: PersonDraftPending. No generation ever came through this binding:
// ExistsOutsideGit (never adopted). The newest generation is not this binding's and the content is not what
// is live: ChangedOutsideGit. shortcut: generations only, not labels or uid; binding_objects replaces this
// in #3599 part 3.
func outsideGit(ctx context.Context, tx pgx.Tx, uid string, row serverRow, hash string) (string, error) {
	now, err := txNow(ctx, tx)
	if err != nil {
		return "", err
	}
	live := false
	if row.Pending != nil {
		var h *string
		var origin string
		var at time.Time
		if err = tx.QueryRow(ctx, `SELECT spec_hash, origin, created_at FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $3`,
			row.NS, row.Name, *row.Pending).Scan(&h, &origin, &at); err != nil {
			return "", err
		}
		if now.Before(at.Add(pendingValidity)) {
			if origin == originPerson && deref(h) != hash {
				return ReasonPersonDraftPending, nil
			}
			live = deref(h) == hash
		}
	}
	var ours, newestOurs bool
	var published *string
	if err = tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM server_versions WHERE namespace = $1 AND name = $2 AND binding_uid = $3::uuid),
			COALESCE((SELECT binding_uid = $3::uuid FROM server_versions WHERE namespace = $1 AND name = $2 ORDER BY version DESC LIMIT 1), false),
			(SELECT spec_hash FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $4)`,
		row.NS, row.Name, uid, row.Published).Scan(&ours, &newestOurs, &published); err != nil {
		return "", err
	}
	switch {
	case !ours:
		return ReasonExistsOutsideGit, nil
	case !newestOurs && !live && deref(published) != hash:
		return ReasonChangedOutsideGit, nil
	}
	return "", nil
}

// resultOf maps an outcome to the contract's results: a labels-only change is unchanged content.
func resultOf(outcome string) string {
	if outcome == outcomeMetadataUpdated {
		return outcomeUnchanged
	}
	return outcome
}
