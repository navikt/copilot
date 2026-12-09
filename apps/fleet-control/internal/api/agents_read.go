package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/model"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// --- storage ---

type profileRow struct {
	NS, Name, UID      string
	RV                 int64
	Labels, Annots     string
	Created            time.Time
	Published, Pending *int
	Revoked            bool
	Latest             int
	Now                time.Time // DB clock at read, for expiry status
}

const profileRowCols = `r.namespace, r.name, r.uid::text, r.resource_version, r.labels::text, r.annotations::text, r.created_at,
	r.published_generation, r.pending_generation, r.revoked,
	(SELECT COALESCE(max(generation), 0) FROM agent_profile_generations g WHERE g.namespace = r.namespace AND g.name = r.name), now()`

func scanProfileRow(row pgx.Row) (profileRow, error) {
	var p profileRow
	err := row.Scan(&p.NS, &p.Name, &p.UID, &p.RV, &p.Labels, &p.Annots, &p.Created, &p.Published, &p.Pending, &p.Revoked, &p.Latest, &p.Now)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errV1NotFound
	}
	return p, err
}

type profileGen struct {
	NS                    string
	Gen                   int
	Spec                  AgentProfileSpec
	Hash                  string
	SubName               string
	SubKind               string
	SubOid, SubDisplay    *string
	ApprovedAt, ExpiresAt *time.Time
	RevokedAt             *time.Time
	CreatedAt             time.Time
	Blocked               bool
	GrantHashes           map[string]string
	grants                map[string]grantRow
}

type grantRow struct {
	By, Oid   string
	Display   *string
	Kind      string
	At        time.Time
	RevokedAt *time.Time
	Basis     string
}

func (g profileGen) submitter(ctx context.Context) *Actor {
	return newActor(ctx, g.SubKind, g.SubName, deref(g.SubOid), deref(g.SubDisplay), g.NS)
}

func (g profileGen) pendingExpiresAt() time.Time { return g.CreatedAt.Add(pendingValidity) }

func loadProfileGen(ctx context.Context, q store.Querier, ns, name string, gen int) (profileGen, error) {
	g := profileGen{NS: ns}
	var spec, hashes string
	err := q.QueryRow(ctx, `SELECT generation, spec::text, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid::text,
		approved_at, expires_at, revoked_at, blocked, grant_hashes::text, created_at,
		(SELECT n.name FROM person_names n WHERE n.ident = submitted_by)
		FROM agent_profile_generations WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, gen).
		Scan(&g.Gen, &spec, &g.Hash, &g.SubName, &g.SubKind, &g.SubOid, &g.ApprovedAt, &g.ExpiresAt, &g.RevokedAt, &g.Blocked, &hashes, &g.CreatedAt, &g.SubDisplay)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, errV1NotFound
	}
	if err != nil {
		return g, err
	}
	if err = json.Unmarshal([]byte(spec), &g.Spec); err != nil {
		return g, err
	}
	if err = json.Unmarshal([]byte(hashes), &g.GrantHashes); err != nil {
		return g, err
	}
	rows, err := q.Query(ctx, `SELECT server, granted_by, COALESCE(granted_by_oid::text, ''), (SELECT n.name FROM person_names n WHERE n.ident = granted_by), granted_by_kind, granted_at, revoked_at, basis FROM agent_profile_grants
		WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, gen)
	if err != nil {
		return g, err
	}
	g.grants = map[string]grantRow{}
	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
		var key string
		var gr grantRow
		scanErr := row.Scan(&key, &gr.By, &gr.Oid, &gr.Display, &gr.Kind, &gr.At, &gr.RevokedAt, &gr.Basis)
		g.grants[key] = gr
		return struct{}{}, scanErr
	})
	if err != nil {
		return g, err
	}
	return g, nil
}

// grantStatus is the live state of each grant in g.
func (d *DB) grantStatus(ctx context.Context, g profileGen) ([]GrantStatus, error) {
	servers, err := store.QueryServers(ctx, d.pool, d.Cluster)
	if err != nil {
		return nil, err
	}
	out := make([]GrantStatus, 0, len(g.Spec.Grants))
	for _, gr := range g.Spec.Grants {
		key := gr.ServerRef.key()
		st := GrantStatus{ServerRef: gr.ServerRef, ContentHash: g.GrantHashes[key]}
		row, granted := g.grants[key]
		if granted {
			at := row.At.UTC()
			st.Granted, st.GrantedBy, st.GrantedAt = row.RevokedAt == nil, newActor(ctx, row.Kind, row.By, row.Oid, deref(row.Display), gr.ServerRef.Namespace), &at
			st.Basis = row.Basis
			switch {
			case row.RevokedAt != nil && row.Basis == "Level" && g.ApprovedAt == nil:
				// F183: revoked by a narrowing, the grant waits for the owner team again; the time is in the history.
				st.GrantedBy, st.GrantedAt = nil, nil
			case row.RevokedAt != nil:
				st.Reason = "AccessRevoked"
			}
			// A server revoked after the grant stops it; republishing does not bring it back.
			st.revokedAt = row.RevokedAt
			var serverRevokedAt *time.Time
			if err := d.pool.QueryRow(ctx, `SELECT min(revoked_at) FROM server_versions WHERE namespace = $1 AND name = $2 AND revoked_at >= $3`,
				gr.ServerRef.Namespace, gr.ServerRef.Name, row.At).Scan(&serverRevokedAt); err != nil {
				return nil, err
			}
			if serverRevokedAt != nil {
				st.Granted, st.Reason = false, "ServerRevoked"
				if st.revokedAt == nil || serverRevokedAt.Before(*st.revokedAt) {
					st.revokedAt = serverRevokedAt
				}
			}
		}
		if i := slices.IndexFunc(servers, func(s model.Server) bool { return s.Key() == key }); i >= 0 && servers[i].Route != nil {
			for _, t := range gr.AllowedTools {
				if !slices.Contains(servers[i].Route.Tools, t) {
					st.MissingTools = append(st.MissingTools, t)
				}
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func (d *DB) profileObject(ctx context.Context, ns, name string) (AgentProfileV1, error) {
	row, err := scanProfileRow(d.pool.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2`, ns, name))
	if err != nil {
		return AgentProfileV1{}, err
	}
	return d.buildProfile(ctx, row)
}

func (d *DB) profileObjects(ctx context.Context, ns string) ([]AgentProfileV1, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 ORDER BY r.name`, ns)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (profileRow, error) { return scanProfileRow(row) })
	if err != nil {
		return nil, err
	}
	out := make([]AgentProfileV1, 0, len(list))
	for _, row := range list {
		obj, err := d.buildProfile(ctx, row)
		if err != nil {
			return nil, err
		}
		out = append(out, obj)
	}
	return out, nil
}

// awaitingProfiles finds pending generations with a grant the caller's teams
// have not given. shortcut: filters in Go over every pending profile; fine
// at dev scale, move the filter to SQL when profiles number in the hundreds.
func (d *DB) awaitingProfiles(ctx context.Context, c caller) ([]AgentProfileV1, error) {
	rows, err := d.pool.Query(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.pending_generation IS NOT NULL ORDER BY r.namespace, r.name`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (profileRow, error) { return scanProfileRow(row) })
	if err != nil {
		return nil, err
	}
	out := []AgentProfileV1{}
	for _, row := range list {
		obj, err := d.buildProfile(ctx, row)
		if err != nil {
			return nil, err
		}
		ex, ok := excerpt(obj, c)
		if !ok || !slices.ContainsFunc(ex.Status.Grants, func(g GrantStatus) bool { return !g.Granted && g.GrantedAt == nil }) {
			continue
		}
		out = append(out, ex)
	}
	return out, nil
}

func (d *DB) buildProfile(ctx context.Context, row profileRow) (AgentProfileV1, error) {
	gen := int64(row.Latest)
	obj := AgentProfileV1{APIVersion: apiGroupVersion, Kind: "AgentProfile", Metadata: meta(row.NS, row.Name, row.UID, row.RV, row.Latest, row.Created, row.Labels, row.Annots)}
	st := &obj.Status
	st.ObservedGeneration = gen
	var pub, pend *profileGen
	if row.Published != nil {
		g, err := loadProfileGen(ctx, d.pool, row.NS, row.Name, *row.Published)
		if err != nil {
			return obj, err
		}
		pub = &g
		obj.Spec = g.Spec
		st.PublishedGeneration, st.PublishedContentHash = g.Gen, g.Hash
		st.SubmittedBy, st.ApprovedAt, st.ExpiresAt = g.submitter(ctx), g.ApprovedAt, g.ExpiresAt
	}
	if row.Pending != nil {
		g, err := loadProfileGen(ctx, d.pool, row.NS, row.Name, *row.Pending)
		if err != nil {
			return obj, err
		}
		pend = &g
		spec := g.Spec
		exp := g.pendingExpiresAt()
		st.Pending = &Pending[AgentProfileSpec]{Generation: g.Gen, ContentHash: g.Hash, SubmittedBy: g.submitter(ctx), ExpiresAt: &exp, Spec: &spec}
		st.needsResubmit = g.SubKind != "User" || g.SubOid == nil
		var approved bool
		if err := d.pool.QueryRow(ctx, `SELECT agent_profile_needs_operator($1, $2, $3), EXISTS (SELECT 1 FROM agent_profile_operator_approvals
			WHERE namespace = $1 AND name = $2 AND generation = $3 AND content_hash = $4)`, row.NS, row.Name, g.Gen, g.Hash).Scan(&st.AwaitingOperatorApproval, &approved); err != nil {
			return obj, err
		}
		st.AwaitingOperatorApproval = st.AwaitingOperatorApproval && !approved && row.Now.Before(exp)
		if pub == nil {
			obj.Spec = g.Spec
		}
	}
	shown := pend
	if shown == nil {
		shown = pub
	}
	if shown != nil {
		grants, err := d.grantStatus(ctx, *shown)
		if err != nil {
			return obj, err
		}
		st.Grants = grants
		var opBy, opOid, opName *string
		if err := d.pool.QueryRow(ctx, `SELECT o.approved_by, o.approved_by_oid::text, (SELECT n.name FROM person_names n WHERE n.ident = o.approved_by) FROM agent_profile_operator_approvals o
			WHERE o.namespace = $1 AND o.name = $2 AND o.generation = $3 AND o.content_hash = $4`, row.NS, row.Name, shown.Gen, shown.Hash).Scan(&opBy, &opOid, &opName); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return obj, err
		}
		if opBy != nil {
			st.OperatorApprovedBy = newActor(ctx, "User", *opBy, deref(opOid), deref(opName), operatorTeamOf(ctx))
		}
	}
	// Readiness is about the published generation, whose grants differ from a pending one's.
	pubGrants := st.Grants
	if pub != nil && pend != nil {
		var err error
		if pubGrants, err = d.grantStatus(ctx, *pub); err != nil {
			return obj, err
		}
	}
	ev, err := lastEvents(ctx, d.pool, "AgentProfile", row.NS, row.Name)
	if err != nil {
		return obj, err
	}
	at := func(actions ...string) time.Time { return latest(ev, row.Created, actions...) }
	published := pub != nil && !row.Revoked
	// DB time from the row read, like enforcement (txNow), so status and refusals agree under pod clock drift.
	expired := published && pub.ExpiresAt != nil && !pub.ExpiresAt.After(row.Now)
	pubReason := "NeverApproved"
	switch {
	case row.Revoked:
		pubReason = "Revoked"
	case published:
		pubReason = "Approved"
	}
	pendReason := "NothingPending"
	if pend != nil {
		pendReason = "AwaitingGrant"
		if !slices.ContainsFunc(st.Grants, func(g GrantStatus) bool { return !g.Granted }) && st.AwaitingOperatorApproval {
			pendReason = "AwaitingOperatorApproval"
		}
	}
	revReason := "NotRevoked"
	if row.Revoked {
		revReason = "RevokedByOwner"
		var by string
		_ = d.pool.QueryRow(ctx, `SELECT by_role FROM resource_status WHERE namespace = $1 AND name = $2 AND kind = 'AgentProfile' AND action = 'agent_profile_revoked'`, row.NS, row.Name).Scan(&by)
		if by == "platform" {
			revReason = "RevokedByPlatform"
		}
	}
	ready, readyReason := false, "PendingApproval"
	switch {
	case row.Revoked:
		readyReason = "Revoked"
	case expired:
		readyReason = "ApprovalExpired"
	// A revoked grant on the published generation refuses runs, so the profile is not ready.
	case published && slices.ContainsFunc(pubGrants, func(g GrantStatus) bool { return !g.Granted }):
		readyReason = "GrantRevoked"
	case published:
		ready, readyReason = true, "Serving"
		if slices.ContainsFunc(pubGrants, func(g GrantStatus) bool { return len(g.MissingTools) > 0 }) {
			readyReason = "ToolsMissing"
		}
	}
	expReason := "NotExpired"
	if expired {
		expReason = "ApprovalExpired"
	}
	pubAt := at("agent_profile_published", "agent_profile_revoked")
	readyAt := pubAt
	if readyReason == "GrantRevoked" {
		readyAt = at("agent_profile_published", "agent_profile_revoked")
		// Ready turned False at the first revocation of a published grant or its server; a later one changes nothing.
		var first *time.Time
		for _, g := range pubGrants {
			if g.revokedAt != nil && g.revokedAt.After(readyAt) && (first == nil || g.revokedAt.Before(*first)) {
				first = g.revokedAt
			}
		}
		if first != nil {
			readyAt = *first
		}
	}
	resubmitReason := "SubmittedByPerson"
	if st.needsResubmit {
		resubmitReason = "SubmitterNotPerson"
	}
	st.Conditions = []Condition{
		cond("ResubmitRequired", st.needsResubmit, resubmitReason, gen, at("agent_profile_submitted", "agent_profile_published")),
		cond("Published", published, pubReason, gen, pubAt),
		cond("PendingApproval", pend != nil, pendReason, gen, at("agent_profile_submitted", "agent_profile_published")),
		cond("Revoked", row.Revoked, revReason, gen, at("agent_profile_revoked", "agent_profile_published")),
		cond("Expired", expired, expReason, gen, pubAt),
		cond("Ready", ready, readyReason, gen, readyAt),
	}
	return obj, nil
}

// operatorQueue returns up to limit profiles after the cursor whose newest generation waits for
// team copilot, and whether more follow. buildProfile decides, so the queue and
// the operatorapproval routes agree; the SQL only narrows the scan to first
// Autonomous generations that wait for team copilot.
func (d *DB) operatorQueue(ctx context.Context, after serverCursor, limit int) ([]AgentProfileV1, bool, error) {
	const batch = 100
	var out []AgentProfileV1
	for {
		rows, err := d.pool.Query(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r
			WHERE r.pending_generation IS NOT NULL AND (r.namespace, r.name) > ($1, $2)
			  AND agent_profile_needs_operator(r.namespace, r.name, r.pending_generation)
			  AND NOT EXISTS (SELECT 1 FROM agent_profile_operator_approvals o JOIN agent_profile_generations g
			      ON g.namespace = o.namespace AND g.name = o.name AND g.generation = o.generation AND g.spec_hash = o.content_hash
			      WHERE o.namespace = r.namespace AND o.name = r.name AND o.generation = r.pending_generation)
			ORDER BY r.namespace, r.name LIMIT $3`, after.Namespace, after.Name, batch)
		if err != nil {
			return nil, false, err
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (profileRow, error) { return scanProfileRow(row) })
		if err != nil {
			return nil, false, err
		}
		for _, row := range list {
			after = serverCursor{Namespace: row.NS, Name: row.Name}
			if *row.Pending != row.Latest {
				continue
			}
			obj, err := d.buildProfile(ctx, row)
			if err != nil {
				return nil, false, err
			}
			if !obj.Status.AwaitingOperatorApproval {
				continue
			}
			if len(out) == limit {
				return out, true, nil
			}
			out = append(out, obj)
		}
		if len(list) < batch {
			return out, false, nil
		}
	}
}
