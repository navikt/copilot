package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

func (d *DB) submitProfile(ctx context.Context, c caller, m ObjectMeta, spec AgentProfileSpec, create bool) error {
	return d.insertProfileGeneration(ctx, c, m, spec, create)
}

func (d *DB) insertProfileGeneration(ctx context.Context, c caller, m ObjectMeta, spec AgentProfileSpec, create bool) error {
	hashes, err := canon.Hashes(spec)
	if err != nil {
		return err
	}
	hash := hashes[0]
	grantHashes := map[string]string{}
	for _, g := range spec.Grants {
		if grantHashes[g.ServerRef.key()], err = grantHash(spec, g); err != nil {
			return err
		}
	}
	ns, name := m.Namespace, m.Name
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if create {
			tag, err := tx.Exec(ctx, `INSERT INTO agent_profile_resources (namespace, name, labels, annotations) VALUES ($1, $2, $3::jsonb, $4::jsonb) ON CONFLICT DO NOTHING`,
				ns, name, jsonText(m.Labels), jsonText(m.Annotations))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return stErr(http.StatusConflict, ReasonAlreadyExists, "agentprofiles %q already exists", name)
			}
		}
		row, err := scanProfileRow(tx.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		if !create {
			if err := requireResourceVersion(m.ResourceVersion, row.RV); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET labels = $3::jsonb, annotations = $4::jsonb WHERE namespace = $1 AND name = $2`,
				ns, name, jsonText(m.Labels), jsonText(m.Annotations)); err != nil {
				return err
			}
			var same bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_profile_generations WHERE namespace = $1 AND name = $2
				AND spec_hash = $5 AND (generation = $4 OR (generation = $3 AND created_at > now() - $6::interval)))`,
				ns, name, row.Pending, row.Published, hash, pendingValidity).Scan(&same); err != nil {
				return err
			}
			if same && !row.Revoked {
				return auditV1(ctx, tx, c, "metadata_updated", "AgentProfile", ns, name, nil, map[string]any{"labels": m.Labels, "annotations": m.Annotations})
			}
		}
		if err := blockedProfileContent(ctx, tx, ns, name, hashes); err != nil {
			return err
		}
		gen := row.Latest + 1
		specJSON, _ := json.Marshal(spec)
		hashJSON, _ := json.Marshal(grantHashes)
		var oid *string
		if c.Oid != "" {
			oid = &c.Oid
		}
		if _, err := tx.Exec(ctx, `INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind,
			submitted_by_oid, grant_hashes) VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8::uuid, $9::jsonb)`,
			ns, name, gen, string(specJSON), hash, c.Ident, c.actor().Kind, oid, string(hashJSON)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET pending_generation = $3 WHERE namespace = $1 AND name = $2`, ns, name, gen); err != nil {
			return err
		}
		if row.Pending != nil {
			if err := auditLapsedGrants(ctx, tx, c, ns, name, *row.Pending); err != nil {
				return err
			}
		}
		return auditV1(ctx, tx, c, "agent_profile_submitted", "AgentProfile", ns, name, &gen, map[string]any{"contentHash": hash, "grantHashes": grantHashes})
	})
}

// lapsed_at marks a grant as reported, so a retry, or audit retention, cannot
// log the same lapse again.
func auditLapsedGrants(ctx context.Context, tx pgx.Tx, c caller, ns, name string, gen int) error {
	rows, err := tx.Query(ctx, `UPDATE agent_profile_grants SET lapsed_at = now()
		WHERE namespace = $1 AND name = $2 AND generation = $3 AND revoked_at IS NULL AND lapsed_at IS NULL
		RETURNING server, content_hash`, ns, name, gen)
	if err != nil {
		return err
	}
	type grant struct{ Server, Hash string }
	grants, err := pgx.CollectRows(rows, pgx.RowToStructByPos[grant])
	if err != nil {
		return err
	}
	slices.SortFunc(grants, func(a, b grant) int { return strings.Compare(a.Server, b.Server) })
	for _, g := range grants {
		if err := auditV1(ctx, tx, c, "grant_lapsed", "AgentProfile", ns, name, &gen, map[string]any{"server": g.Server, "contentHash": g.Hash}); err != nil {
			return err
		}
	}
	return nil
}

// grantVisible is errV1NotFound unless the caller is in the profile's team
// or ref is granted in its pending or published generation. It runs right
// after the row lock, before any check that reveals state, so a stranger
// gets the same 404 for a missing profile and one that is not theirs.
func grantVisible(ctx context.Context, tx pgx.Tx, c caller, row profileRow, ref TypedRef) error {
	if c.in(row.NS) {
		return nil
	}
	var granted bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_profile_generations WHERE namespace = $1 AND name = $2
		AND generation IN ($3, $4) AND grant_hashes ? $5)`, row.NS, row.Name, row.Pending, row.Published, ref.key()).Scan(&granted); err != nil {
		return err
	}
	if !granted {
		return errV1NotFound
	}
	return nil
}

// grantProfile gives one grant on the pending generation. The profile is
// published once every grant in that generation is given and the team has
// approved it (publishIfComplete).
func (d *DB) grantProfile(ctx context.Context, c caller, ns, name string, gen int, ref TypedRef, hash string) error {
	expired := false
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := scanProfileRow(tx.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		if err = grantVisible(ctx, tx, c, row, ref); err != nil {
			return err
		}
		if row.Pending == nil || *row.Pending != gen {
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the one awaiting approval", gen)
		}
		g, err := loadProfileGen(ctx, tx, ns, name, gen)
		if err != nil {
			return err
		}
		// First, so a seeded draft names the real reason instead of a hash or state conflict.
		if g.SubKind != "User" || g.SubOid == nil {
			return stErr(http.StatusForbidden, ReasonSubmitterNotPerson, "the pending generation has no person as submitter; a person must submit it again")
		}
		want, ok := g.GrantHashes[ref.key()]
		i := slices.IndexFunc(g.Spec.Grants, func(gr AgentGrantV1) bool { return gr.ServerRef.key() == ref.key() })
		if !ok || i < 0 {
			// Before the expiry check: only a grant in this generation may write an approval_expired row.
			return conflict("serverRef", ReasonGrantNotInGeneration, "generation %d grants nothing on %s", gen, ref.key())
		}
		if err = approvableProfileAfterRevoke(ctx, tx, row, g.CreatedAt); err != nil {
			return err
		}
		now, err := txNow(ctx, tx)
		if err != nil {
			return err
		}
		if !now.Before(g.pendingExpiresAt()) {
			expired = true
			if auditErr := auditLapsedGrants(ctx, tx, c, ns, name, gen); auditErr != nil {
				return auditErr
			}
			// Record the stored hash, never the caller's.
			return auditV1(ctx, tx, c, "approval_expired", "AgentProfile", ns, name, &gen, map[string]any{"outcome": "expired", "server": ref.key(), "contentHash": want, "expiresAt": g.pendingExpiresAt()})
		}
		switch {
		case want != hash || !strings.HasPrefix(hash, canon.Prefix) || !strings.HasPrefix(g.Hash, canon.Prefix):
			return conflict("contentHash", ReasonContentHashMismatch, "contentHash does not match the grant on %s", ref.key())
		case *g.SubOid == c.Oid || g.SubName == c.Ident:
			return stErr(http.StatusForbidden, ReasonSelfApproval, "the submitter cannot grant access to their own profile")
		}
		if err = profileGenNotBlocked(ctx, tx, ns, name, g); err != nil {
			return err
		}
		// FOR SHARE waits for, and blocks, a concurrent server write.
		if _, err = tx.Exec(ctx, `SELECT 1 FROM servers WHERE namespace = $1 AND name = $2 FOR SHARE`, ref.Namespace, ref.Name); err != nil {
			return err
		}
		if err = checkGrantServers(ctx, tx, g.Spec.Grants[i:i+1]); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_by_kind, granted_by_oid, granted_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'User', $7::uuid, clock_timestamp()) ON CONFLICT DO NOTHING`, ns, name, gen, ref.key(), hash, c.Ident, c.Oid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("serverRef", ReasonAlreadyGranted, "access to %s is already granted", ref.key())
		}
		if err := auditV1(ctx, tx, c, "agent_profile_access_granted", "AgentProfile", ns, name, &gen, map[string]any{"server": ref.key(), "contentHash": hash}); err != nil {
			return err
		}
		return publishIfComplete(ctx, tx, c, ns, name, gen, g)
	})
	if err == nil && expired {
		return errPendingExpired(gen)
	}
	return err
}

// profileGenNotBlocked is blockedProfileContent over every hash of g.
func profileGenNotBlocked(ctx context.Context, tx pgx.Tx, ns, name string, g profileGen) error {
	hashes, err := canon.Hashes(g.Spec)
	if err != nil {
		return err
	}
	if !slices.Contains(hashes, g.Hash) {
		hashes = append(hashes, g.Hash)
	}
	return blockedProfileContent(ctx, tx, ns, name, hashes)
}

// teamApproveProfile is the approval by another member of the profile's own
// team on the whole pending generation (#3583, design part 9 B3). The handler
// checks that the caller is in ns; auth refuses a person token without oid.
func (d *DB) teamApproveProfile(ctx context.Context, c caller, ns, name string, gen int, hash string) error {
	expired := false
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := scanProfileRow(tx.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		if row.Pending == nil || *row.Pending != gen {
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the one awaiting approval", gen)
		}
		g, err := loadProfileGen(ctx, tx, ns, name, gen)
		if err != nil {
			return err
		}
		if g.SubKind != "User" || g.SubOid == nil {
			return stErr(http.StatusForbidden, ReasonSubmitterNotPerson, "the pending generation has no person as submitter; a person must submit it again")
		}
		if err = approvableProfileAfterRevoke(ctx, tx, row, g.CreatedAt); err != nil {
			return err
		}
		now, err := txNow(ctx, tx)
		if err != nil {
			return err
		}
		if !now.Before(g.pendingExpiresAt()) {
			expired = true
			if auditErr := auditLapsedGrants(ctx, tx, c, ns, name, gen); auditErr != nil {
				return auditErr
			}
			return auditV1(ctx, tx, c, "approval_expired", "AgentProfile", ns, name, &gen, map[string]any{"outcome": "expired", "team": ns, "contentHash": g.Hash, "expiresAt": g.pendingExpiresAt()})
		}
		switch {
		case hash != g.Hash || !strings.HasPrefix(hash, canon.Prefix):
			return conflict("contentHash", ReasonContentHashMismatch, "contentHash does not match the pending generation")
		case *g.SubOid == c.Oid || g.SubName == c.Ident:
			return stErr(http.StatusForbidden, ReasonSelfApproval, "the submitter cannot approve their own profile")
		}
		if err = profileGenNotBlocked(ctx, tx, ns, name, g); err != nil {
			return err
		}
		var wasOperator bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_profile_operator_approvals WHERE namespace = $1 AND name = $2 AND generation = $3
			AND (approved_by_oid = $4::uuid OR approved_by = $5))`, ns, name, gen, c.Oid, c.Ident).Scan(&wasOperator); err != nil {
			return err
		}
		if wasOperator {
			return stErr(http.StatusForbidden, ReasonSelfApproval, "you already approved generation %d for team copilot; the team needs another person", gen)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
			VALUES ($1, $2, $3, $4, $5, $6::uuid) ON CONFLICT DO NOTHING`, ns, name, gen, hash, c.Ident, c.Oid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("generation", ReasonAlreadyGranted, "the team has already approved generation %d", gen)
		}
		if err := auditV1(ctx, tx, c, "agent_profile_team_approved", "AgentProfile", ns, name, &gen, map[string]any{"contentHash": hash}); err != nil {
			return err
		}
		return publishIfComplete(ctx, tx, c, ns, name, gen, g)
	})
	if err == nil && expired {
		return errPendingExpired(gen)
	}
	return err
}

// publishIfComplete publishes generation gen once every grant in it is given
// and another member of the profile's team has approved it (#3583).
func publishIfComplete(ctx context.Context, tx pgx.Tx, c caller, ns, name string, gen int, g profileGen) error {
	var granted int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM agent_profile_grants WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, gen).Scan(&granted); err != nil {
		return err
	}
	var teamApproved bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_profile_team_approvals WHERE namespace = $1 AND name = $2 AND generation = $3 AND content_hash = $4)`, ns, name, gen, g.Hash).Scan(&teamApproved); err != nil {
		return err
	}
	// F154: the first Autonomous generation also needs team copilot.
	var needsOp, opApproved bool
	if err := tx.QueryRow(ctx, `SELECT agent_profile_needs_operator($1, $2, $3), EXISTS (SELECT 1 FROM agent_profile_operator_approvals
		WHERE namespace = $1 AND name = $2 AND generation = $3 AND content_hash = $4)`, ns, name, gen, g.Hash).Scan(&needsOp, &opApproved); err != nil {
		return err
	}
	// #3583: every grant and another member of the profile's team, in either order.
	if granted < len(g.Spec.Grants) || !teamApproved || (needsOp && !opApproved) {
		// Touch the resource so resourceVersion and the ETag move.
		_, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET revoked = revoked WHERE namespace = $1 AND name = $2`, ns, name)
		return err
	}
	// Every server may have changed since its grant: lock them all in key
	// order and check each grant is still valid before publishing.
	for _, gr := range g.Spec.Grants { // sorted by serverRef at validation
		if _, err := tx.Exec(ctx, `SELECT 1 FROM servers WHERE namespace = $1 AND name = $2 FOR SHARE`, gr.ServerRef.Namespace, gr.ServerRef.Name); err != nil {
			return err
		}
	}
	if err := checkGrantServers(ctx, tx, g.Spec.Grants); err != nil {
		return err
	}
	var stale bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_profile_grants a JOIN server_versions v
		ON v.namespace = split_part(a.server, '/', 1) AND v.name = split_part(a.server, '/', 2)
		WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND (a.revoked_at IS NOT NULL OR v.revoked_at > a.granted_at))`, ns, name, gen).Scan(&stale); err != nil {
		return err
	}
	if stale {
		return conflict("serverRef", ReasonGrantRevokedSinceApproval, "a grant was revoked, or its server revoked, after it was given; submit the profile again")
	}
	var before string
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT g.spec->>'principal' FROM agent_profile_resources r JOIN agent_profile_generations g
		ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
		WHERE r.namespace = $1 AND r.name = $2), '')`, ns, name).Scan(&before); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET published_generation = $3, pending_generation = NULL, revoked = false
		WHERE namespace = $1 AND name = $2`, ns, name, gen); err != nil {
		return err
	}
	if before != "" && before != g.Spec.Principal {
		// The publish trigger stamps principal_changed_at: bindings approved before it no longer serve.
		if err := cancelProfileJobs(ctx, tx, c, ns, name, ReasonProfilePrincipalChanged); err != nil {
			return err
		}
	}
	// The six months run from the oldest grant, not the last one (#2731); a profile without grants from now.
	if _, err := tx.Exec(ctx, `UPDATE agent_profile_generations SET approved_at = now(), expires_at = COALESCE((SELECT min(granted_at) FROM agent_profile_grants
		WHERE namespace = $1 AND name = $2 AND generation = $3), now()) + $4::interval
		WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, gen, approvalValidity); err != nil {
		return err
	}
	return auditV1(ctx, tx, c, "agent_profile_published", "AgentProfile", ns, name, &gen, map[string]any{"contentHash": g.Hash})
}

// blockedProfileContent is 422 when any of hashes matches a blocked or revoked
// generation on this profile. Every revoke of a profile blocks its content;
// older rows without blocked=true, with a hash outside the current canon
// prefix, or with an empty/unparseable spec_hash fail closed.
var canonHash = regexp.MustCompile(`^` + regexp.QuoteMeta(canon.Prefix) + `[0-9a-f]{64}$`)

func blockedProfileContent(ctx context.Context, tx pgx.Tx, ns, name string, hashes []string) error {
	errBlocked := invalid("spec", "this content is blocked and can never be published again").because(ReasonContentBlocked)
	if len(hashes) == 0 || slices.Contains(hashes, "") {
		return errBlocked
	}
	rows, err := tx.Query(ctx, `SELECT g.spec_hash, g.spec::text FROM agent_profile_generations g
		JOIN agent_profile_resources r ON r.namespace = g.namespace AND r.name = g.name
		WHERE g.namespace = $1 AND g.name = $2
		  AND (g.blocked OR g.revoked_at IS NOT NULL OR (r.revoked AND (g.generation = r.published_generation OR r.published_generation IS NULL)))`, ns, name)
	if err != nil {
		return err
	}
	type blockedRow struct {
		Hash string
		Spec string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[blockedRow])
	if err != nil {
		return err
	}
	for _, b := range list {
		if !canonHash.MatchString(b.Hash) || slices.Contains(hashes, b.Hash) {
			return errBlocked
		}
		var spec AgentProfileSpec
		if err = json.Unmarshal([]byte(b.Spec), &spec); err != nil {
			return errBlocked
		}
		// Generations from before #3756 hashed an identity, which the spec no
		// longer has: compare the content as it reads today too.
		if spec, err = validateProfileSpec(spec); err != nil {
			return errBlocked
		}
		current, err := canon.Hashes(spec)
		if err != nil || len(current) == 0 {
			return errBlocked
		}
		for _, h := range current {
			if slices.Contains(hashes, h) {
				return errBlocked
			}
		}
	}
	return nil
}

// approvableProfileAfterRevoke refuses pending generations created at or before
// the latest revocation. It does not rely on revoke clearing pending_generation:
// rows written by older versions may still carry a pre-revoke pending generation
// or have revoked=true without revoked_at on the revoked generation, and both
// fail closed.
func approvableProfileAfterRevoke(ctx context.Context, tx pgx.Tx, row profileRow, created time.Time) error {
	var after bool
	if err := tx.QueryRow(ctx, `SELECT CASE
		WHEN $4 AND ($5::int IS NULL OR NOT EXISTS (
			SELECT 1 FROM agent_profile_generations
			WHERE namespace = $1 AND name = $2 AND generation = $5 AND revoked_at IS NOT NULL
		)) THEN false
		WHEN $4 THEN COALESCE($3 > max(revoked_at), false)
		ELSE COALESCE($3 > max(revoked_at), true)
	END FROM agent_profile_generations WHERE namespace = $1 AND name = $2`, row.NS, row.Name, created, row.Revoked, row.Published).Scan(&after); err != nil {
		return err
	}
	if after {
		return nil
	}
	return conflict("generation", ReasonProfileRevoked, "profile was revoked; submit a new generation to restart it")
}

// revokeProfileV1 revokes the whole published profile, or with ref only
// that grant. Every full revoke blocks the generation and clears any pending
// generation: a restart is a new submission with different content.
func (d *DB) revokeProfileV1(ctx context.Context, c caller, by, ns, name, reason string, ref *TypedRef) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := scanProfileRow(tx.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		if ref != nil {
			if err := grantVisible(ctx, tx, c, row, *ref); err != nil {
				return err
			}
		}
		if row.Published == nil || row.Revoked {
			return conflict("", ReasonNotPublished, "profile is not published")
		}
		if ref != nil {
			tag, err := tx.Exec(ctx, `UPDATE agent_profile_grants SET revoked_at = clock_timestamp() WHERE namespace = $1 AND name = $2 AND generation = $3 AND server = $4 AND revoked_at IS NULL`,
				ns, name, *row.Published, ref.key())
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return conflict("serverRef", ReasonNoActiveGrant, "no active grant on %s", ref.key())
			}
			// Touch the resource so resourceVersion moves.
			if _, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET revoked = revoked WHERE namespace = $1 AND name = $2`, ns, name); err != nil {
				return err
			}
			return auditV1(ctx, tx, c, "agent_profile_access_revoked", "AgentProfile", ns, name, row.Published, map[string]any{"reason": reason, "server": ref.key()})
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_profile_resources SET revoked = true, pending_generation = NULL WHERE namespace = $1 AND name = $2`, ns, name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_profile_generations SET revoked_at = clock_timestamp(), blocked = true WHERE namespace = $1 AND name = $2 AND generation = $3`, ns, name, *row.Published); err != nil {
			return err
		}
		return auditV1(ctx, tx, c, "agent_profile_revoked", "AgentProfile", ns, name, row.Published, map[string]any{"reason": reason, "blocked": true, "by": by})
	})
}

// seedProfileV1 stores a seeded profile as generation 1 by kind System. A
// seeded author is not a person, so nobody can grant it until a person
// submits it again.
func (d *DB) seedProfileV1(ctx context.Context, p AgentProfile) error {
	spec := AgentProfileSpec{
		Principal: PrincipalDelegated,
		Quota:     AgentQuotaV1{MaxInFlight: p.Quota.MaxInFlight, RequestsPerMinute: p.Quota.RPM, DailyCallsPerUser: p.Quota.DailyCallsPerUser, DailyCalls: p.Quota.DailyCalls},
		DPIA:      &AgentDPIAV1{Owner: p.DPIA.Owner, Reference: p.DPIA.Reference},
	}
	for _, g := range p.Grants {
		ns, name, _ := strings.Cut(g.Route, "/")
		spec.Grants = append(spec.Grants, AgentGrantV1{ServerRef: TypedRef{Group: apiGroup, Kind: "MCPServer", Namespace: ns, Name: name}, AllowedTools: g.Tools, MaxRisk: "Read"})
	}
	spec, err := validateProfileSpec(spec)
	if err != nil {
		return err
	}
	err = d.insertProfileGeneration(ctx, caller{Ident: "seed", Kind: "System"}, ObjectMeta{Namespace: p.Namespace, Name: p.Name}, spec, true)
	if se, ok := errors.AsType[*statusError](err); ok && se.reason == "AlreadyExists" {
		return nil
	}
	return err
}

// cancelProfileJobs stops the profile's queued and leased jobs. Its bindings
// keep their live rows but stop serving: each recorded the old principal, so
// the team submits it again (PendingApproval, ProfilePrincipalChanged).
func cancelProfileJobs(ctx context.Context, tx pgx.Tx, c caller, ns, name, reason string) error {
	rows, err := tx.Query(ctx, `UPDATE runtime_jobs j SET command = 'cancel', state = CASE WHEN j.state = 'queued' THEN 'cancelled' ELSE j.state END, updated_at = now(), `+stopSet("j", keepAny, "$3", "'System'", "'fleet-control'", "''", "''", false)+`
		WHERE j.team = $1 AND j.submitted_spec->'agentProfile'->>'namespace' = $1 AND j.submitted_spec->'agentProfile'->>'name' = $2
		  AND j.state IN ('queued', 'leased') AND j.command <> 'kill' RETURNING j.id`, ns, name, reason)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	audits := make([]store.AuditRow, 0, len(ids))
	for _, id := range ids {
		audits = append(audits, jobAuditRow(c, "job_cancel", ns, id, map[string]any{"after": "cancelled", "reason": reason, "agentProfile": ns + "/" + name}))
	}
	return store.InsertAudits(ctx, tx, audits)
}

// operatorApproveProfile is team copilot's approval of the first Autonomous
// generation of a profile (F154). The approver is neither the submitter nor
// the team approver; the publish trigger checks the same.
func (d *DB) operatorApproveProfile(ctx context.Context, c caller, ns, name string, gen int, hash string) error {
	if c.Oid == "" {
		return stErr(http.StatusForbidden, ReasonApproverNoOid, "your token has no oid; the four-eyes check needs one")
	}
	expired := false
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		row, err := scanProfileRow(tx.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, ns, name))
		if err != nil {
			return err
		}
		if row.Pending == nil || *row.Pending != gen {
			return conflict("generation", ReasonGenerationNotPending, "generation %d is not the one awaiting approval", gen)
		}
		g, err := loadProfileGen(ctx, tx, ns, name, gen)
		if err != nil {
			return err
		}
		if g.SubKind != "User" || g.SubOid == nil {
			return stErr(http.StatusForbidden, ReasonSubmitterNotPerson, "the pending generation has no person as submitter; a person must submit it again")
		}
		now, err := txNow(ctx, tx)
		if err != nil {
			return err
		}
		if err = approvableProfileAfterRevoke(ctx, tx, row, g.CreatedAt); err != nil {
			return err
		}
		if !now.Before(g.pendingExpiresAt()) {
			expired = true
			return auditV1(ctx, tx, c, "approval_expired", "AgentProfile", ns, name, &gen, map[string]any{"outcome": "expired", "role": "operator", "contentHash": g.Hash})
		}
		var needsOp, wasTeam, wasGrantor, teamDone bool
		if err = tx.QueryRow(ctx, `SELECT agent_profile_needs_operator($1, $2, $3), EXISTS (SELECT 1 FROM agent_profile_team_approvals
			WHERE namespace = $1 AND name = $2 AND generation = $3 AND (approved_by_oid = $4::uuid OR approved_by = $5)),
			EXISTS (SELECT 1 FROM agent_profile_grants WHERE namespace = $1 AND name = $2 AND generation = $3 AND (granted_by_oid = $4::uuid OR granted_by = $5)),
			EXISTS (SELECT 1 FROM agent_profile_team_approvals WHERE namespace = $1 AND name = $2 AND generation = $3 AND content_hash = $6)`,
			ns, name, gen, c.Oid, c.Ident, g.Hash).Scan(&needsOp, &wasTeam, &wasGrantor, &teamDone); err != nil {
			return err
		}
		switch {
		case hash != g.Hash || !strings.HasPrefix(hash, canon.Prefix):
			return conflict("contentHash", ReasonContentHashMismatch, "contentHash does not match the pending generation")
		case *g.SubOid == c.Oid || g.SubName == c.Ident:
			return stErr(http.StatusForbidden, ReasonSelfApproval, "the submitter cannot approve their own profile")
		case wasTeam:
			return stErr(http.StatusForbidden, ReasonSelfApproval, "you already approved generation %d for the team; team copilot needs another person", gen)
		case wasGrantor: // W2 (#3760): Autonomous has no grants today; defence in depth with the trigger.
			return stErr(http.StatusForbidden, ReasonSelfApproval, "you granted access in generation %d; team copilot needs another person", gen)
		case !needsOp:
			return conflict("spec.principal", ReasonOperatorApprovalNotNeeded, "generation %d does not make the profile Autonomous for the first time; team %s approves it alone", gen, ns)
		case !teamDone:
			return conflict("generation", ReasonGenerationNotPending, "generation %d waits for team %s first", gen, ns)
		}
		if err = profileGenNotBlocked(ctx, tx, ns, name, g); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO agent_profile_operator_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid)
			VALUES ($1, $2, $3, $4, $5, $6::uuid) ON CONFLICT DO NOTHING`, ns, name, gen, hash, c.Ident, c.Oid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return conflict("generation", ReasonAlreadyGranted, "team copilot has already approved generation %d", gen)
		}
		if err := auditV1(ctx, tx, c, "agent_profile_operator_approved", "AgentProfile", ns, name, &gen, map[string]any{"contentHash": hash}); err != nil {
			return err
		}
		return publishIfComplete(ctx, tx, c, ns, name, gen, g)
	})
	if err == nil && expired {
		return errPendingExpired(gen)
	}
	return err
}
