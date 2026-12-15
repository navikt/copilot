package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/model"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// auditV1 writes an audit row with the actor's form and oid in their own
// columns. detail never holds an oid. version mirrors generation.
func auditV1(ctx context.Context, tx pgx.Tx, c caller, action, kind, ns, name string, gen *int, detail map[string]any) error {
	if c.CI && len(c.CIAudit) > 0 {
		if detail == nil {
			detail = make(map[string]any)
		}
		for k, v := range c.CIAudit {
			detail[k] = v
		}
	}
	detail = auditRequestDetail(ctx, detail)
	return store.InsertAudit(ctx, tx, store.AuditRow{Actor: c.Ident, ActorKind: c.actor().Kind, ActorOid: c.Oid, ActorClientID: c.Azp,
		Action: action, ResourceKind: kind, Namespace: ns, Name: name, Version: gen, Generation: gen, Detail: detail})
}

func auditRequestDetail(ctx context.Context, detail map[string]any) map[string]any {
	request, _ := ctx.Value(apisRequestKey{}).(apisRequest)
	if detail == nil && (request.environment != "" || request.correlationID != "") {
		detail = make(map[string]any)
	}
	if request.environment != "" {
		detail["environment"] = request.environment
	}
	if request.correlationID != "" {
		detail["correlationId"] = request.correlationID
	}
	return detail
}

// blockedContent is 422 when any of hashes equals a blocked generation's
// hash on this resource. Hashes compare as whole strings (see canon.Hashes).
func blockedContent(ctx context.Context, tx pgx.Tx, table, ns, name string, hashes []string) error {
	var blocked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE namespace = $1 AND name = $2 AND blocked AND spec_hash = ANY($3))`, ns, name, hashes).Scan(&blocked); err != nil {
		return err
	}
	if blocked {
		return invalid("spec", "this content is blocked and can never be published again").because(ReasonContentBlocked)
	}
	return nil
}

// submitServer is POST (create) and PUT. It returns the changed fields
// (non-nil) when the generation auto-published. read, when non-nil, runs in
// the same transaction after the write, so the caller answers with its own generation.
func (d *DB) submitServer(ctx context.Context, c caller, platform string, m ObjectMeta, spec MCPServerSpec, sv model.Server, create bool, idem *serverIdempotency, read func(*DB) error) ([]string, error) {
	var auto []string
	submit := func(tx pgx.Tx) error {
		if create {
			tag, err := tx.Exec(ctx, `INSERT INTO servers (namespace, name, status, labels, annotations) VALUES ($1, $2, 'draft', $3::jsonb, $4::jsonb) ON CONFLICT DO NOTHING`,
				sv.Namespace, sv.Name, jsonText(m.Labels), jsonText(m.Annotations))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return stErr(http.StatusConflict, ReasonAlreadyExists, "mcpservers %q already exists", sv.Name)
			}
		}
		row, err := lockServerRow(ctx, tx, sv.Namespace, sv.Name)
		if err != nil {
			return err
		}
		if !create {
			if err = requireResourceVersion(m.ResourceVersion, row.RV); err != nil {
				return err
			}
		}
		res, err := submitServerTx(ctx, tx, d.Cluster, platform, c, row, m, spec, sv, create)
		if res.Outcome == outcomePublished {
			auto = append([]string{}, res.Changed...)
		}
		return err
	}
	write := func(tx pgx.Tx) error {
		if err := submit(tx); err != nil || read == nil {
			return err
		}
		return read(d.inTx(tx))
	}
	if idem != nil {
		err := d.submitIdempotent(ctx, idem, sv.Namespace, sv.Name, write)
		if idem.replayed || err != nil {
			return nil, err
		}
		return auto, nil
	}
	if err := pgx.BeginFunc(ctx, d.pool, write); err != nil {
		return nil, err
	}
	return auto, nil
}

// Outcomes of submitServerTx.
const (
	outcomePublished        = "published"
	outcomeAwaitingApproval = "awaitingApproval"
	outcomeUnchanged        = "unchanged"
	outcomeMetadataUpdated  = "metadataUpdated"
)

// SubmitResult is what submitServerTx did to one server.
type SubmitResult struct {
	Outcome     string
	Generation  int
	ContentHash string
	// Changed lists the top-level spec fields that differ from the published generation.
	Changed []string
	// Stored is true when this submission wrote a new generation or superseded a CI draft.
	Stored bool
}

// submitDecision is decideSubmit's read-only verdict on one submission.
type submitDecision struct {
	Hash   string
	hashes []string
	// Match is the live generation (pending first, then published) with the
	// same content, 0 for none. MatchPending says which.
	Match        int
	MatchPending bool
	specJSON     []byte
	Change       model.Change
	// Publish: the new generation auto-publishes.
	Publish bool
}

// decideSubmit is the submit decision without writes, on a row locked or
// read in tx: content match, blocked content, classification (C14, F129),
// the ROS rule, and the external-server rules (design v2). Rules for a new
// generation run after the content match, so an unchanged re-apply of a
// legacy spec still passes. submitServerTx and the applysets preview share it.
func decideSubmit(ctx context.Context, tx pgx.Tx, cluster, platform string, c caller, row serverRow, spec MCPServerSpec, sv model.Server, created bool) (submitDecision, error) {
	var d submitDecision
	var err error
	if d.hashes, err = canon.Hashes(spec); err != nil {
		return d, err
	}
	d.Hash = d.hashes[0]
	if !created && row.Status != "revoked" {
		var now time.Time
		if now, err = txNow(ctx, tx); err != nil {
			return d, err
		}
		for _, v := range []*int{row.Pending, row.Published} {
			if v == nil || d.Match != 0 {
				continue
			}
			var h, kind *string
			var at time.Time
			if err = tx.QueryRow(ctx, `SELECT spec_hash, created_at, submitted_by_kind FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $3`, row.NS, row.Name, *v).Scan(&h, &at, &kind); err != nil {
				return d, err
			}
			// A person resubmitting an Application's (the smoke's) draft gets a generation of their own to approve.
			if v == row.Pending && deref(kind) == "Application" && !c.CI && c.actor().Kind == "User" {
				continue
			}
			// An expired pending generation does not count: the same content may be submitted again.
			if live := v == row.Published || now.Before(at.Add(pendingValidity)); live && deref(h) == d.Hash {
				d.Match, d.MatchPending = *v, v == row.Pending
			}
		}
		if d.Match != 0 {
			return d, nil
		}
	}
	if err = blockedContent(ctx, tx, "server_versions", row.NS, row.Name, d.hashes); err != nil {
		return d, err
	}
	registryOnly := spec.Upstream == nil
	if registryOnly && spec.DataCategory == "" {
		return d, errDataCategoryRequired()
	}
	external := sv.RegistryName != "" && externalName(platform, row.NS, sv.RegistryName)
	if err = checkRemoteOnly(platform, row.NS, spec, external, row.Published == nil); err != nil {
		return d, err
	}
	// Advisory: without the routes lock. Every publish checks again under it.
	servers, err := store.QueryServers(ctx, tx, cluster)
	if err != nil {
		return d, err
	}
	if err = remoteTaken(servers, row.NS, row.Name, spec.Registry); err != nil {
		return d, err
	}
	if d.specJSON, err = json.Marshal(spec); err != nil {
		return d, err
	}
	if d.Change, err = classifySubmit(ctx, tx, row, row.NS, row.Name, d.specJSON, c.CI || c.Kind == "Application"); err != nil {
		return d, err
	}
	// Owner decision 2026-12-06: a server without upstream that is new or
	// changes registry name or remotes needs a ROS and the platform team, also in dev.
	// Owner decision 10 (2026-12-15): every change to an external name waits for the platform team.
	if external {
		d.Change.Reasons = append(d.Change.Reasons, "registry name outside the team's prefix")
		d.Change.Escalates = true
	}
	identity := d.Change.Identity && spec.Upstream == nil
	if identity && spec.RosRef == "" {
		return d, errRosRequiredRegistry()
	}
	// F181: an escalation waits for the platform team in dev-* too.
	d.Publish = !d.Change.Escalates
	return d, nil
}

// submitServerTx is the submit on a row the caller already locked
// (lockServerRow) in tx. A new generation is made only when the spec differs
// from both the live pending and the published one, or when the server is
// revoked (restart). Otherwise only labels and annotations change. created
// means this transaction inserted the row. The caller checks resourceVersion;
// CI (applysets) checks its expected state instead.
func submitServerTx(ctx context.Context, tx pgx.Tx, cluster, platform string, c caller, row serverRow, m ObjectMeta, spec MCPServerSpec, sv model.Server, created bool) (SubmitResult, error) {
	if c.CI && (!uuidRegex.MatchString(c.BindingUID) || c.CIActorID <= 0) {
		return SubmitResult{}, errors.New("a CI submission needs a binding uid and an actor id")
	}
	d, err := decideSubmit(ctx, tx, cluster, platform, c, row, spec, sv, created)
	res := SubmitResult{ContentHash: d.Hash, Generation: d.Match}
	if err != nil {
		return res, err
	}
	metaChanged := false
	if !created {
		if err = tx.QueryRow(ctx, `SELECT $1::jsonb IS DISTINCT FROM $3::jsonb OR $2::jsonb IS DISTINCT FROM $4::jsonb`,
			row.Labels, row.Annots, jsonText(m.Labels), jsonText(m.Annotations)).Scan(&metaChanged); err != nil {
			return res, err
		}
		// A CI retry with the same metadata writes nothing: no resourceVersion bump, no audit row.
		if metaChanged || !c.CI {
			if _, err = tx.Exec(ctx, `UPDATE servers SET labels = $3::jsonb, annotations = $4::jsonb WHERE namespace = $1 AND name = $2`,
				sv.Namespace, sv.Name, jsonText(m.Labels), jsonText(m.Annotations)); err != nil {
				return res, err
			}
		}
	}
	if d.Match != 0 {
		superseded := false
		if !d.MatchPending && c.CI && row.Pending != nil {
			if superseded, err = supersedeCIDraft(ctx, tx, c, row); err != nil {
				return res, err
			}
			res.Stored = superseded
		}
		switch {
		case d.MatchPending:
			res.Outcome = outcomeAwaitingApproval
		case metaChanged && !superseded: // design.md:87: a revert is unchanged, even with new labels
			res.Outcome = outcomeMetadataUpdated
		default:
			res.Outcome = outcomeUnchanged
		}
		if c.CI && !metaChanged {
			return res, nil
		}
		return res, auditV1(ctx, tx, c, "metadata_updated", "MCPServer", sv.Namespace, sv.Name, nil, map[string]any{"labels": m.Labels, "annotations": m.Annotations})
	}
	version := row.Latest + 1
	res.Generation, res.Changed = version, d.Change.Changed
	var registry *string
	if sv.Registry != nil {
		r := string(sv.Registry)
		registry = &r
	}
	if err = insertServerVersion(ctx, tx, c, sv, version, registry, d.specJSON, d.Hash); err != nil {
		return res, err
	}
	res.Stored = true
	if d.Publish {
		res.Outcome = outcomePublished
		prev, _, perr := publishedServerSpec(ctx, tx, sv.Namespace, sv.Name)
		if perr != nil {
			return res, perr
		}
		if perr = autoPublish(ctx, tx, cluster, c, sv, version, d.Hash, row.Pending, d.Change.Changed); perr != nil {
			return res, perr
		}
		// An auto-publish never widens (classifySubmit), so no pending profile becomes covered.
		_, perr = reconcileLevelGrants(ctx, tx, c, sv.Namespace, sv.Name, version, prev, spec, "")
		return res, perr
	}
	res.Outcome = outcomeAwaitingApproval
	if _, err := tx.Exec(ctx, `UPDATE servers SET pending_version = $3, updated_at = now() WHERE namespace = $1 AND name = $2`, sv.Namespace, sv.Name, version); err != nil {
		return res, err
	}
	return res, auditV1(ctx, tx, c, "draft_submitted", "MCPServer", sv.Namespace, sv.Name, &version, map[string]any{"contentHash": d.Hash, "replaced": row.Pending, "escalations": d.Change.Reasons, "origin": c.origin()})
}

// supersedeCIDraft drops the pending generation when CI reverts to the
// published content and that draft came from the same binding. A person's
// draft stays (applysets refuses it with PersonDraftPending).
func supersedeCIDraft(ctx context.Context, tx pgx.Tx, c caller, row serverRow) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE servers s SET pending_version = NULL, updated_at = now()
		FROM server_versions v WHERE s.namespace = $1 AND s.name = $2 AND v.namespace = s.namespace AND v.name = s.name
		AND v.version = s.pending_version AND v.submitted_by_kind = 'CI' AND v.binding_uid = $3::uuid`, row.NS, row.Name, c.BindingUID)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, auditV1(ctx, tx, c, "draft_superseded", "MCPServer", row.NS, row.Name, row.Pending, map[string]any{"origin": originCI})
}

// insertServerVersion stores a new generation. A CI caller (applysets) is
// kind CI with no oid: submitted_by is ci:<binding uid>, with the binding and
// GitHub's numeric actor_id beside it. No GitHub username is stored.
func insertServerVersion(ctx context.Context, tx pgx.Tx, c caller, sv model.Server, version int, registry *string, specJSON []byte, hash string) error {
	kind, by, oid := c.actor().Kind, c.Ident, &c.Oid
	var bindingUID *string
	var actorID *int64
	if c.CI {
		kind, by, oid, bindingUID, actorID = "CI", "ci:"+c.BindingUID, nil, &c.BindingUID, &c.CIActorID
	}
	_, err := tx.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, registry,
		submitted_by, submitted_by_kind, submitted_by_oid, spec, spec_hash, origin, binding_uid, ci_actor_id)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7::uuid, $8::jsonb, $9, $10, $11::uuid, $12)`,
		sv.Namespace, sv.Name, version, registry, by, kind, oid, string(specJSON), hash, c.origin(), bindingUID, actorID)
	return err
}

// checkRemoteOnly applies remoteOnlyRegistry to a team's server without
// upstream that has an external name or is new. Submit, approve and rollback share it.
func checkRemoteOnly(platform, ns string, spec MCPServerSpec, external, isNew bool) error {
	if spec.Upstream != nil || platform != "" && ns == platform || !external && !isNew {
		return nil
	}
	return remoteOnlyRegistry(spec.Registry)
}

func errDataCategoryRequired() error {
	return invalid("spec.dataCategory", "an MCP server without upstream needs spec.dataCategory: Aapen, Intern or Fortrolig; submit the version again with it")
}

func errRosRequiredRegistry() error {
	return invalid("spec.rosRef", "a new MCP server without upstream, or a change to its registry name, remotes or ROS, needs a risk assessment (ROS): set spec.rosRef to its link").because(ReasonRosRequired)
}

// classifySubmit compares a new generation with the published one. No
// published generation, a revoked server or a published generation the
// platform team never approved (approved_via NULL) always escalates.
func classifySubmit(ctx context.Context, tx pgx.Tx, row serverRow, ns, name string, next []byte, ci bool) (model.Change, error) {
	if row.Status != "published" || row.Published == nil {
		return model.Classify(nil, next, ci), nil
	}
	var prev string
	var via *string
	if err := tx.QueryRow(ctx, `SELECT v.spec::text, v.approved_via FROM server_versions v
		WHERE v.namespace = $1 AND v.name = $2 AND v.version = $3`, ns, name, *row.Published).Scan(&prev, &via); err != nil {
		return model.Change{}, err
	}
	c := model.Classify(json.RawMessage(prev), next, ci)
	if via == nil {
		// Keep Identity: the ROS rule for servers without upstream applies here too.
		return model.Change{Escalates: true, Reasons: []string{"the published version was not approved by the platform team"}, Changed: c.Changed, Identity: c.Identity}, nil
	}
	return c, nil
}

// autoPublish publishes an owner-team change that adds no access, in the
// submit transaction, with the same route-lock and snapshot-budget checks
// as approveServer. A pending generation it replaces is dropped.
func autoPublish(ctx context.Context, tx pgx.Tx, cluster string, c caller, sv model.Server, version int, hash string, replaced *int, changed []string) error {
	before, err := lockRoutes(ctx, tx, cluster)
	if err != nil {
		return err
	}
	if err := remoteTaken(before, sv.Namespace, sv.Name, sv.Registry); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE server_versions SET approved_by = 'auto', approved_at = now(), published_at = now(), approved_via = 'auto'
		WHERE namespace = $1 AND name = $2 AND version = $3`, sv.Namespace, sv.Name, version); err != nil {
		return err
	}
	var reg *string
	if sv.RegistryName != "" {
		reg = &sv.RegistryName
	}
	if _, err := tx.Exec(ctx, `UPDATE servers SET published_version = $3, pending_version = NULL, status = 'published', registry_name = $4, updated_at = now()
		WHERE namespace = $1 AND name = $2`, sv.Namespace, sv.Name, version, reg); err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			return conflict("spec.registry.name", ReasonRegistryNameTaken, "registry name is used by another server")
		}
		return err
	}
	if err := checkRoutesFit(ctx, tx, cluster, sv.Namespace, before); err != nil {
		return err
	}
	detail := map[string]any{"contentHash": hash, "approvedBy": "auto", "changed": changed, "replaced": replaced, "origin": c.origin()}
	return auditV1(ctx, tx, c, "auto_published", "MCPServer", sv.Namespace, sv.Name, &version, detail)
}

// approveServer publishes the pending generation. The approver is a member
// of the platform team and never the submitter (F181). The submitter is a
// User with an oid, or CI (applysets) with none.
func (d *DB) approveServer(ctx context.Context, c caller, platform, ns, name string, gen int, hash string) error {
	expired := false
	var pending []pendingRef
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := lockServerRow(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		if row.Pending == nil || *row.Pending != gen {
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the one awaiting approval", gen)
		}
		v, err := loadVersion(ctx, tx, ns, name, gen)
		if err != nil {
			return err
		}
		if err = approvableAfterRevoke(ctx, tx, row.Status, ns, name, v.CreatedAt); err != nil {
			return err
		}
		now, err := txNow(ctx, tx)
		if err != nil {
			return err
		}
		if !now.Before(v.expiresAt()) {
			// Commit only the audit row; the caller gets 410. Record the stored hash, never the caller's.
			expired = true
			return auditV1(ctx, tx, c, "approval_expired", "MCPServer", ns, name, &gen, map[string]any{"outcome": "expired", "contentHash": deref(v.Hash), "expiresAt": v.expiresAt()})
		}
		switch {
		case v.Hash == nil || *v.Hash != hash || !strings.HasPrefix(hash, canon.Prefix):
			return conflict("contentHash", ReasonContentHashMismatch, "contentHash does not match the pending generation")
		// A CI generation has no oid (decision Q1): any eligible approver may approve it.
		case (deref(v.SubKind) != "User" || v.SubOid == nil) && (deref(v.SubKind) != "CI" || v.SubOid != nil):
			return stErr(http.StatusForbidden, ReasonSubmitterNotPerson, "the pending generation has no person as submitter; a person must submit it again")
		case c.Oid == "":
			// self_approved compares oids; an empty one would also fail the uuid cast below.
			return stErr(http.StatusForbidden, ReasonApproverNoOid, "the approver has no object id")
		case platform == "" || !c.in(platform):
			return stErr(http.StatusForbidden, ReasonNotPlatformTeam, "only the platform team approves MCP server versions")
		case v.RegName != nil && !registryNameUsable(platform, ns, *v.RegName, v.Spec.Upstream == nil, v.Origin == originCI):
			return invalid("spec.registry.name", "generation %d has registry name %q, which team %s may not use", gen, *v.RegName, ns).because(ReasonRegistryNameNotYours)
		case v.Spec.Upstream == nil && v.Spec.DataCategory == "":
			// A generation an older pod accepted without a data category.
			return errDataCategoryRequired()
		}
		// A generation an older pod accepted with keys a remote-only entry may not publish.
		if err = checkRemoteOnly(platform, ns, v.Spec, v.RegName != nil && externalName(platform, ns, *v.RegName), row.Published == nil); err != nil {
			return err
		}
		hashes := []string{hash}
		if err = blockedContent(ctx, tx, "server_versions", ns, name, hashes); err != nil {
			return err
		}
		if err = validateConfidentialToolRisk(v.Spec, model.ResolveToolRisk(v.Spec.AllowedTools, v.Spec.ToolRisk, v.Spec.DefaultRisk)); err != nil {
			return err
		}
		if err = validateConsumerAccess(v.Spec); err != nil {
			return err
		}
		// A generation an older pod accepted with case-variant keys is refused here.
		if err = registryKeyCase(v.Spec.Registry); err != nil {
			return err
		}
		// A generation an older pod accepted without ROS is refused here.
		if v.Spec.Upstream == nil && v.Spec.RosRef == "" {
			raw, _ := json.Marshal(v.Spec)
			change, cerr := classifySubmit(ctx, tx, row, ns, name, raw, v.Origin == originCI)
			if cerr != nil {
				return cerr
			}
			if change.Identity {
				return errRosRequiredRegistry()
			}
		}
		// Routes are locked after the expiry and approver checks, so neither waits on the route lock.
		before, err := lockRoutes(ctx, tx, d.Cluster)
		if err != nil {
			return err
		}
		if err = remoteTaken(before, ns, name, v.Spec.Registry); err != nil {
			return err
		}
		if v.SubOid != nil && *v.SubOid == c.Oid || v.SubName == c.Ident {
			return stErr(http.StatusForbidden, ReasonSelfApproval, "you submitted generation %d; another person in the platform team must approve it", gen)
		}
		prev, _, err := publishedServerSpec(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE server_versions SET approved_by = $4, approved_by_oid = $5::uuid, approved_at = now(), published_at = now(), self_approved = false, approved_via = 'platform'
			WHERE namespace = $1 AND name = $2 AND version = $3`, ns, name, gen, c.Ident, c.Oid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE servers SET published_version = $3, pending_version = NULL, status = 'published', registry_name = $4, updated_at = now()
			WHERE namespace = $1 AND name = $2`, ns, name, gen, v.RegName); err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
				return conflict("spec.registry.name", ReasonRegistryNameTaken, "registry name is used by another server")
			}
			return err
		}
		if err := checkRoutesFit(ctx, tx, d.Cluster, ns, before); err != nil {
			return err
		}
		detail := map[string]any{"contentHash": hash, "submittedBy": v.SubName, "outcome": "approved"}
		if err := auditV1(ctx, tx, c, "approved_published", "MCPServer", ns, name, &gen, detail); err != nil {
			return err
		}
		p, rerr := reconcileLevelGrants(ctx, tx, c, ns, name, gen, prev, v.Spec, c.Ident)
		pending = p
		return rerr
	})
	if err == nil && expired {
		return errPendingExpired(gen)
	}
	if err == nil {
		d.grantPendingByLevel(ctx, c, pending)
	}
	return err
}

// approvableAfterRevoke lets a revoked server be approved only for a
// generation submitted after the revocation (a restart). It does not rely
// on revoke clearing pending_version: rows revoked by older versions still
// carry the generation that was pending then.
func approvableAfterRevoke(ctx context.Context, tx pgx.Tx, status, ns, name string, created time.Time) error {
	switch status {
	case "draft", "published":
		return nil
	case "revoked":
		var after bool
		if err := tx.QueryRow(ctx, `SELECT COALESCE($3 > max(revoked_at), false) FROM server_versions WHERE namespace = $1 AND name = $2`, ns, name, created).Scan(&after); err != nil {
			return err
		}
		if after {
			return nil
		}
	}
	return conflict("generation", ReasonServerRevoked, "server is %s; submit a new generation to restart it", status)
}

// revokeServer stops the published generation. It is final for that
// generation: rollback never undoes it.
// generation, when set, must be the published one.
func (d *DB) revokeServer(ctx context.Context, c caller, by, ns, name, reason string, block bool, generation *int) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := lockServerRow(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		if row.Status != "published" {
			return conflict("", ReasonNotPublished, "server is %s, not published", row.Status)
		}
		if generation != nil && *generation != *row.Published {
			return conflict("generation", ReasonFromGenerationMismatch, "the published generation is %d", *row.Published)
		}
		if _, err := tx.Exec(ctx, `UPDATE servers SET status = 'revoked', pending_version = NULL, updated_at = now() WHERE namespace = $1 AND name = $2`, ns, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE server_versions SET revoked_at = clock_timestamp(), blocked = blocked OR $4 WHERE namespace = $1 AND name = $2 AND version = $3`, ns, name, *row.Published, block); err != nil {
			return err
		}
		return auditV1(ctx, tx, c, "revoked", "MCPServer", ns, name, row.Published, map[string]any{"reason": reason, "blocked": block, "by": by})
	})
}

// rollbackServer republishes an earlier published generation. fromGeneration
// must be the published one. Target conflicts return 409 and spec policy
// refusals return 422. A refusal never skips to an older generation.
func (d *DB) rollbackServer(ctx context.Context, c caller, platform, by, ns, name string, from int, to *int, reason string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := lockServerRow(ctx, tx, ns, name)
		if err != nil {
			return err
		}
		before, err := lockRoutes(ctx, tx, d.Cluster)
		if err != nil {
			return err
		}
		if row.Status != "published" {
			return conflict("", ReasonRollbackRevoked, "server is %s; rollback never lifts a revocation", row.Status)
		}
		if *row.Published != from {
			return conflict("fromGeneration", ReasonFromGenerationMismatch, "the published generation is %d", *row.Published)
		}
		target := 0
		if to != nil {
			target = *to
		} else if err = tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) FROM server_versions WHERE namespace = $1 AND name = $2 AND published_at IS NOT NULL AND version < $3`, ns, name, from).Scan(&target); err != nil {
			return err
		}
		if target < 1 || target >= from {
			return conflict("toGeneration", ReasonRollbackTargetNotEligible, "rollback goes only to an earlier generation that was published before")
		}
		v, err := loadVersion(ctx, tx, ns, name, target)
		if errors.Is(err, errV1NotFound) || (err == nil && v.PublishedAt == nil) {
			return conflict("toGeneration", ReasonRollbackTargetNotEligible, "generation %d was never published", target)
		}
		if err != nil {
			return err
		}
		// Only to a generation the platform team approved, directly or as an
		// owner change that added no access (auto) or a git seed (#2634).
		var via *string
		if err := tx.QueryRow(ctx, `SELECT approved_via FROM server_versions WHERE namespace = $1 AND name = $2 AND version = $3`, ns, name, target).Scan(&via); err != nil {
			return err
		}
		if via == nil {
			return conflict("toGeneration", ReasonRollbackTargetNotApproved, "generation %d was not approved by the platform team", target)
		}
		var refused bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM server_versions WHERE namespace = $1 AND name = $2 AND (revoked_at IS NOT NULL OR blocked) AND spec_hash = $3)`, ns, name, v.Hash).Scan(&refused); err != nil {
			return err
		}
		switch {
		case v.Blocked:
			return conflict("toGeneration", ReasonGenerationBlocked, "generation %d is blocked", target)
		case v.RevokedAt != nil:
			return conflict("toGeneration", ReasonGenerationRevoked, "generation %d was revoked", target)
		case refused:
			return conflict("toGeneration", ReasonContentRefused, "generation %d has the same content as a revoked or blocked generation", target)
		}
		if v.RegName != nil && !registryNameUsable(platform, ns, *v.RegName, v.Spec.Upstream == nil, v.Origin == originCI) {
			return invalid("spec.registry.name", "generation %d has registry name %q, which team %s may not use", target, *v.RegName, ns).because(ReasonRegistryNameNotYours)
		}
		// Only external names here: a published own-prefix entry from before the rule may roll back.
		if err := checkRemoteOnly(platform, ns, v.Spec, v.RegName != nil && externalName(platform, ns, *v.RegName), false); err != nil {
			return err
		}
		if err := remoteTaken(before, ns, name, v.Spec.Registry); err != nil {
			return err
		}
		if err := validateConfidentialToolRisk(v.Spec, model.ResolveToolRisk(v.Spec.AllowedTools, v.Spec.ToolRisk, v.Spec.DefaultRisk)); err != nil {
			return err
		}
		if err := validateConsumerAccess(v.Spec); err != nil {
			return err
		}
		// A generation an older pod accepted with case-variant keys is refused here, as in approval.
		if err := registryKeyCase(v.Spec.Registry); err != nil {
			return err
		}
		prev, _, perr := publishedServerSpec(ctx, tx, ns, name)
		if perr != nil {
			return perr
		}
		// F183: a rollback to a looser level is a widening, which team copilot approves as a new generation.
		if levelWidens(prev, v.Spec) {
			return conflict("toGeneration", ReasonRollbackTargetNotApproved, "generation %d gives other teams more access without consent; submit it as a new generation for team copilot to approve", target)
		}
		if _, err := tx.Exec(ctx, `UPDATE servers SET published_version = $3, registry_name = $4, updated_at = now() WHERE namespace = $1 AND name = $2`, ns, name, target, v.RegName); err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
				return conflict("spec.registry.name", ReasonRegistryNameTaken, "registry name is used by another server")
			}
			return err
		}
		if err := checkRoutesFit(ctx, tx, d.Cluster, ns, before); err != nil {
			return err
		}
		if err := auditV1(ctx, tx, c, "rolled_back", "MCPServer", ns, name, &target, map[string]any{"reason": reason, "from": from, "by": by}); err != nil {
			return err
		}
		_, rerr := reconcileLevelGrants(ctx, tx, c, ns, name, target, prev, v.Spec, "")
		return rerr
	})
}
