package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// --- storage ---

// legacySpecSQL builds a v1alpha1 spec from the pre-005 columns, for
// versions written before 005. It has no dataCategory.
const legacySpecSQL = `(CASE WHEN v.route_path IS NULL THEN '{}'::jsonb ELSE jsonb_build_object(
		'upstream', jsonb_build_object('app', split_part(v.target, ':', 3), 'url', v.upstream_url),
		'allowedTools', (SELECT jsonb_agg(t ORDER BY t COLLATE "C") FROM unnest(v.tools) t)) END
	|| CASE WHEN v.registry IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('registry', v.registry) END)`

type serverRow struct {
	NS, Name, UID      string
	RV                 int64
	Labels, Annots     string
	Created            time.Time
	Status             string
	Published, Pending *int
	Latest             int
}

const serverRowCols = `s.namespace, s.name, s.uid::text, s.resource_version, s.labels::text, s.annotations::text, s.created_at, s.status,
	s.published_version, s.pending_version, (SELECT COALESCE(max(version), 0) FROM server_versions x WHERE x.namespace = s.namespace AND x.name = s.name)`

func scanServerRow(row pgx.Row) (serverRow, error) {
	var s serverRow
	err := row.Scan(&s.NS, &s.Name, &s.UID, &s.RV, &s.Labels, &s.Annots, &s.Created, &s.Status, &s.Published, &s.Pending, &s.Latest)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errV1NotFound
	}
	return s, err
}

func lockServerRow(ctx context.Context, tx pgx.Tx, ns, name string) (serverRow, error) {
	s, err := scanServerRow(tx.QueryRow(ctx, `SELECT `+serverRowCols+` FROM servers s WHERE s.namespace = $1 AND s.name = $2 FOR UPDATE`, ns, name))
	if err != nil {
		return s, err
	}
	// Its own statement after the lock: the locking statement's snapshot predates the wait, so a version
	// committed meanwhile would be missed.
	err = tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) FROM server_versions WHERE namespace = $1 AND name = $2`, ns, name).Scan(&s.Latest)
	return s, err
}

type versionRow struct {
	NS                         string
	Version                    int
	Origin                     string
	Spec                       MCPServerSpec
	Hash                       *string
	SubKind                    *string
	SubName                    string
	ApprovedBy                 *string
	ApprovedAt, PublishedAt    *time.Time
	RevokedAt                  *time.Time
	CreatedAt                  time.Time
	Blocked                    bool
	SubOid, RegName, ApprovOid *string
	SubDisplay, ApprovDisplay  *string
}

func (v versionRow) submitter(ctx context.Context) *Actor {
	kind := deref(v.SubKind)
	if kind == "" && v.SubName == "seed" {
		kind = "System" // rows before 005; migration 009 does the same for audit
	}
	return newActor(ctx, kind, v.SubName, deref(v.SubOid), deref(v.SubDisplay), v.NS)
}

func (v versionRow) expiresAt() time.Time { return v.CreatedAt.Add(pendingValidity) }

// txNow is the database clock for the transaction. Every expiry decision uses it,
// so a pod clock that drifts from Postgres cannot make the checks disagree.
func txNow(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var now time.Time
	err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now)
	return now, err
}

func (v versionRow) approver(ctx context.Context) *Actor {
	if v.ApprovedBy == nil {
		return nil
	}
	if *v.ApprovedBy == "auto" || *v.ApprovedBy == "seed" {
		return newActor(ctx, "System", *v.ApprovedBy, "", "", "")
	}
	return newActor(ctx, "User", *v.ApprovedBy, deref(v.ApprovOid), deref(v.ApprovDisplay), operatorTeamOf(ctx))
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func loadVersion(ctx context.Context, q store.Querier, ns, name string, version int) (versionRow, error) {
	v := versionRow{NS: ns}
	var spec string
	err := q.QueryRow(ctx, `SELECT v.version, COALESCE(v.spec, `+legacySpecSQL+`)::text, v.spec_hash, v.submitted_by_kind, v.submitted_by,
		v.approved_by, v.approved_at, v.published_at, v.revoked_at, v.blocked, v.submitted_by_oid::text, v.registry->>'name', v.approved_by_oid::text, v.created_at, v.origin,
		(SELECT n.name FROM person_names n WHERE n.ident = v.submitted_by), (SELECT n.name FROM person_names n WHERE n.ident = v.approved_by)
		FROM server_versions v WHERE v.namespace = $1 AND v.name = $2 AND v.version = $3`, ns, name, version).
		Scan(&v.Version, &spec, &v.Hash, &v.SubKind, &v.SubName, &v.ApprovedBy, &v.ApprovedAt, &v.PublishedAt, &v.RevokedAt, &v.Blocked, &v.SubOid, &v.RegName, &v.ApprovOid, &v.CreatedAt, &v.Origin, &v.SubDisplay, &v.ApprovDisplay)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, errV1NotFound
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal([]byte(spec), &v.Spec)
}

// lastEvents returns the time of the newest event per action for one
// resource. It reads resource_status, which outlives audit retention.
func lastEvents(ctx context.Context, q store.Querier, kind, ns, name string, legacy []string) (map[string]time.Time, error) {
	rows, err := q.Query(ctx, `SELECT action, max(at) FROM resource_status WHERE namespace = $1 AND name = $2
		AND (kind = $3 OR (kind = '' AND action = ANY($4))) GROUP BY action`, ns, name, kind, legacy)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
		var a string
		var t time.Time
		scanErr := row.Scan(&a, &t)
		out[a] = t
		return struct{}{}, scanErr
	})
	return out, err
}

func latest(ev map[string]time.Time, fallback time.Time, actions ...string) time.Time {
	t := fallback
	for _, a := range actions {
		if e, ok := ev[a]; ok && e.After(t) {
			t = e
		}
	}
	return t
}

func meta(ns, name, uid string, rv int64, gen int, created time.Time, labels, annots string) ObjectMeta {
	c := created.UTC()
	return ObjectMeta{Name: name, Namespace: ns, UID: uid, ResourceVersion: strconv.FormatInt(rv, 10), Generation: int64(gen),
		CreationTimestamp: &c, Labels: jsonMap(labels), Annotations: jsonMap(annots)}
}

// serverObject builds the full MCPServer for its owner team.
func (d *DB) serverObject(ctx context.Context, ns, name string) (MCPServer, error) {
	return serverObject(ctx, d.pool, ns, name)
}

func serverObject(ctx context.Context, q store.Querier, ns, name string) (MCPServer, error) {
	row, err := scanServerRow(q.QueryRow(ctx, `SELECT `+serverRowCols+` FROM servers s WHERE s.namespace = $1 AND s.name = $2`, ns, name))
	if err != nil {
		return MCPServer{}, err
	}
	return buildServer(ctx, q, row)
}

func (d *DB) serverObjects(ctx context.Context, teams []string, after serverCursor, limit int) ([]MCPServer, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+serverRowCols+` FROM servers s WHERE s.namespace = ANY($1)
		AND (s.namespace, s.name) > ($2, $3) ORDER BY s.namespace, s.name LIMIT $4`, nonNil(teams), after.Namespace, after.Name, limit)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (serverRow, error) { return scanServerRow(row) })
	if err != nil {
		return nil, err
	}
	out := make([]MCPServer, 0, len(list))
	for _, row := range list {
		obj, err := buildServer(ctx, d.pool, row)
		if err != nil {
			return nil, err
		}
		out = append(out, obj)
	}
	return out, nil
}

func buildServer(ctx context.Context, q store.Querier, row serverRow) (MCPServer, error) {
	obj := MCPServer{APIVersion: apiGroupVersion, Kind: "MCPServer", Metadata: meta(row.NS, row.Name, row.UID, row.RV, row.Latest, row.Created, row.Labels, row.Annots)}
	gen := int64(row.Latest)
	st := &obj.Status
	st.ObservedGeneration = gen
	var pub *versionRow
	if row.Published != nil {
		v, err := loadVersion(ctx, q, row.NS, row.Name, *row.Published)
		if err != nil {
			return obj, err
		}
		pub = &v
		obj.Spec = v.Spec
		st.PublishedGeneration, st.PublishedContentHash = v.Version, deref(v.Hash)
		st.SubmittedBy, st.ApprovedBy, st.ApprovedAt = v.submitter(ctx), v.approver(ctx), v.ApprovedAt
	}
	if row.Pending != nil {
		v, err := loadVersion(ctx, q, row.NS, row.Name, *row.Pending)
		if err != nil {
			return obj, err
		}
		spec := v.Spec
		exp := v.expiresAt()
		st.Pending = &Pending[MCPServerSpec]{Generation: v.Version, ContentHash: deref(v.Hash), SubmittedBy: v.submitter(ctx), ExpiresAt: &exp, Spec: &spec}
		if pub == nil {
			obj.Spec = v.Spec // never published: spec is the latest submitted
		}
	}
	if obj.Spec.Upstream != nil {
		st.Route = &RouteStatus{Path: "/mcp/" + row.NS + "/" + row.Name}
	}
	ev, err := lastEvents(ctx, q, "MCPServer", row.NS, row.Name, serverActions)
	if err != nil {
		return obj, err
	}
	at := func(actions ...string) time.Time { return latest(ev, row.Created, actions...) }
	pubAt := at("approved_published", "auto_published", "rolled_back", "revoked")
	published, revoked := row.Status == "published", row.Status == "revoked"
	pubReason := "NeverApproved"
	switch {
	case revoked:
		pubReason = "Revoked"
	case published && ev["rolled_back"].After(at("approved_published", "auto_published")):
		pubReason = "RolledBack"
	case published:
		pubReason = "Approved"
	}
	pendReason := "NothingPending"
	if row.Pending != nil {
		pendReason = "AwaitingPlatformTeam"
	}
	revReason := "NotRevoked"
	if revoked {
		revReason = "RevokedByOwner"
		var by string
		_ = q.QueryRow(ctx, `SELECT by_role FROM resource_status WHERE namespace = $1 AND name = $2 AND action = 'revoked' ORDER BY at DESC LIMIT 1`, row.NS, row.Name).Scan(&by)
		if by == "platform" {
			revReason = "RevokedByPlatform"
		}
		if pub != nil && pub.Blocked {
			revReason = "Blocked"
		}
	}
	readyReason := "Serving"
	switch {
	case revoked:
		readyReason = "Revoked"
	case !published:
		readyReason = "PendingApproval"
	}
	st.Conditions = []Condition{
		cond("Published", published, pubReason, gen, pubAt),
		cond("PendingApproval", row.Pending != nil, pendReason, gen, at("draft_submitted", "approved_published", "auto_published")),
		cond("Revoked", revoked, revReason, gen, at("revoked", "approved_published", "auto_published")),
		cond("Ready", published, readyReason, gen, pubAt),
	}
	return obj, nil
}
