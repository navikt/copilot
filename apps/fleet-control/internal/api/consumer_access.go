package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/canon"
)

// Consumer access level grants (F183, option B). One grant per (profile,
// generation, server) as before; basis says whether the owner team consented
// (Consent) or the server's level covered every tool the profile asks for
// (Level). Only fleet-control writes basis.

// levelGrantsTx gives a Level grant on every other team's server in spec
// whose published level covers all the tools the grant asks for. The caller
// holds the profile row lock. Each server row is locked FOR SHARE before its
// level is read, in serverRef order (as publishIfComplete), so a narrowing
// publish (FOR UPDATE) either commits first and is read here, or waits for
// this transaction: no Level grant is written from a level read before a
// narrowing.
func levelGrantsTx(ctx context.Context, tx pgx.Tx, c caller, ns, name string, gen int, spec AgentProfileSpec, hashes map[string]string) error {
	for _, gr := range spec.Grants { // sorted by serverRef at validation
		ref := gr.ServerRef
		if ref.Namespace == ns {
			continue // G5b: the team's own servers are granted by the submission
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM servers WHERE namespace = $1 AND name = $2 FOR SHARE`, ref.Namespace, ref.Name); err != nil {
			return err
		}
		// Its own statement after the lock, so a publish committed while this waited is seen.
		srv, ok, err := publishedServerSpec(ctx, tx, ref.Namespace, ref.Name)
		if err != nil {
			return err
		}
		k := ref.key()
		// A legacy or missing grant hash gets no grant, as grantProfile refuses it.
		if !ok || !levelCovers(srv, gr.AllowedTools) || !strings.HasPrefix(hashes[k], canon.Prefix) {
			continue
		}
		// A Level grant revoked by a narrowing comes back when a later level covers it again.
		tag, err := tx.Exec(ctx, `INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_by_kind, granted_at, basis)
			VALUES ($1, $2, $3, $4, $5, 'level', 'System', clock_timestamp(), 'Level')
			ON CONFLICT (namespace, name, generation, server) DO UPDATE SET revoked_at = NULL, lapsed_at = NULL, granted_at = clock_timestamp(), content_hash = EXCLUDED.content_hash
			WHERE agent_profile_grants.basis = 'Level' AND agent_profile_grants.revoked_at IS NOT NULL`, ns, name, gen, k, hashes[k])
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		detail := map[string]any{"server": k, "contentHash": hashes[k], "consumerAccess": srv.ConsumerAccess}
		if err := auditV1(ctx, tx, c, "grant.granted_by_level", "AgentProfile", ns, name, &gen, detail); err != nil {
			return err
		}
		// The owner team sees its new consumer under its own server.
		if err := auditV1(ctx, tx, c, "grant.granted_by_level", "MCPServer", ref.Namespace, ref.Name, nil,
			map[string]any{"agentProfile": ns + "/" + name, "generation": gen, "consumerAccess": srv.ConsumerAccess}); err != nil {
			return err
		}
	}
	return nil
}

// publishedServerSpec is the spec of the published, unrevoked generation; ok is false for none.
func publishedServerSpec(ctx context.Context, q pgx.Tx, ns, name string) (MCPServerSpec, bool, error) {
	var raw string
	err := q.QueryRow(ctx, `SELECT v.spec::text FROM servers s JOIN server_versions v ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version
		WHERE s.namespace = $1 AND s.name = $2 AND s.status = 'published' AND v.revoked_at IS NULL AND NOT v.blocked`, ns, name).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return MCPServerSpec{}, false, nil
	}
	if err != nil {
		return MCPServerSpec{}, false, err
	}
	var spec MCPServerSpec
	ok := json.Unmarshal([]byte(raw), &spec) == nil // unparsable: fail closed, no level
	return spec, ok, nil
}

// pendingRef is a pending profile generation that may now be covered.
type pendingRef struct {
	NS, Name string
	Gen      int
}

// reconcileLevelGrants runs in the transaction that publishes generation gen
// of server ns/name (row locked FOR UPDATE), with prev the spec published
// before it. It audits a level change, revokes every Level grant next no
// longer covers (the grant is pending again; Consent grants stay), and queues
// one notice per consumer team that lost a grant. It returns the pending
// profile generations that ask for this server and have no grant: after
// commit, grantPendingByLevel gives those next covers.
func reconcileLevelGrants(ctx context.Context, tx pgx.Tx, c caller, ns, name string, gen int, prev, next MCPServerSpec, approvedBy string) ([]pendingRef, error) {
	key := ns + "/" + name
	if accessName(prev.ConsumerAccess) != accessName(next.ConsumerAccess) {
		change := "narrowing"
		if levelWidens(prev, next) {
			change = "widening"
		}
		detail := map[string]any{"from": accessName(prev.ConsumerAccess), "to": accessName(next.ConsumerAccess), "change": change}
		if approvedBy != "" {
			detail["approvedBy"] = approvedBy
		}
		if err := auditV1(ctx, tx, c, "consumer_access_changed", "MCPServer", ns, name, &gen, detail); err != nil {
			return nil, err
		}
	}
	rows, err := tx.Query(ctx, `SELECT a.namespace, a.name, a.generation, COALESCE(g.spec->'grants', 'null')::text FROM agent_profile_grants a
		JOIN agent_profile_generations g ON g.namespace = a.namespace AND g.name = a.name AND g.generation = a.generation
		JOIN agent_profile_resources r ON r.namespace = a.namespace AND r.name = a.name
		WHERE a.server = $1 AND a.basis = 'Level' AND a.revoked_at IS NULL AND a.lapsed_at IS NULL
		  AND (a.generation = r.pending_generation OR (a.generation = r.published_generation AND NOT r.revoked))
		ORDER BY 1, 2, 3`, key)
	if err != nil {
		return nil, err
	}
	type levelGrant struct {
		NS, Name string
		Gen      int
		Grants   string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[levelGrant])
	if err != nil {
		return nil, err
	}
	notified := map[string]bool{}
	for _, lg := range list {
		var grants []AgentGrantV1
		bad := json.Unmarshal([]byte(lg.Grants), &grants) != nil // unparsable: revoked (fail closed)
		i := slices.IndexFunc(grants, func(g AgentGrantV1) bool { return g.ServerRef.key() == key })
		if !bad && i >= 0 && levelCovers(next, grants[i].AllowedTools) {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_profile_grants SET revoked_at = clock_timestamp() WHERE namespace = $1 AND name = $2 AND generation = $3 AND server = $4`,
			lg.NS, lg.Name, lg.Gen, key); err != nil {
			return nil, err
		}
		if err := auditV1(ctx, tx, c, "grant.revoked_by_level", "AgentProfile", lg.NS, lg.Name, &lg.Gen,
			map[string]any{"server": key, "serverGeneration": gen, "consumerAccess": accessName(next.ConsumerAccess)}); err != nil {
			return nil, err
		}
		if err := auditV1(ctx, tx, c, "grant.revoked_by_level", "MCPServer", ns, name, &gen,
			map[string]any{"agentProfile": lg.NS + "/" + lg.Name, "generation": lg.Gen}); err != nil {
			return nil, err
		}
		if !notified[lg.NS] {
			notified[lg.NS] = true
			if err := queueNoticeTo(ctx, tx, lg.NS, key, "AgentProfile", lg.NS, lg.Name, lg.Gen, "access-revoked", "owner"); err != nil {
				return nil, err
			}
		}
	}
	if !levelWidens(prev, next) {
		return nil, nil
	}
	prow, qerr := tx.Query(ctx, `SELECT r.namespace, r.name, r.pending_generation FROM agent_profile_resources r
		JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.pending_generation
		WHERE r.namespace <> $2 AND g.grant_hashes ? $1 AND NOT EXISTS (SELECT 1 FROM agent_profile_grants a
			WHERE a.namespace = g.namespace AND a.name = g.name AND a.generation = g.generation AND a.server = $1 AND a.revoked_at IS NULL)
		ORDER BY 1, 2`, key, ns)
	if qerr != nil {
		return nil, qerr
	}
	return pgx.CollectRows(prow, pgx.RowToStructByPos[pendingRef])
}

func accessName(level string) string {
	if level == "" {
		return accessApproveAll
	}
	return level
}

// grantPendingByLevel gives Level grants to pending generations a widening
// publish now covers, each in its own transaction with the usual lock order
// (kill switch, profile, servers), so it never waits on a profile while
// holding a server. Only a person's live submission qualifies; a seeded
// draft, an expired or a pre-revoke generation keeps waiting. A failure
// leaves the generation pending: the owner team can still grant it.
func (d *DB) grantPendingByLevel(ctx context.Context, c caller, refs []pendingRef) {
	for _, p := range refs {
		err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
			if err := lockSwitchShared(ctx, tx); err != nil {
				return err
			}
			row, err := scanProfileRow(tx.QueryRow(ctx, `SELECT `+profileRowCols+` FROM agent_profile_resources r WHERE r.namespace = $1 AND r.name = $2 FOR UPDATE`, p.NS, p.Name))
			if err != nil {
				return err
			}
			if row.Pending == nil || *row.Pending != p.Gen {
				return nil
			}
			g, err := loadProfileGen(ctx, tx, p.NS, p.Name, p.Gen)
			if err != nil {
				return err
			}
			if g.SubKind != "User" || g.SubOid == nil {
				return nil
			}
			now, err := txNow(ctx, tx)
			if err != nil {
				return err
			}
			if !now.Before(g.pendingExpiresAt()) {
				return nil
			}
			// The checks grantProfile makes on stored content: a pre-revoke or blocked generation stays pending (logged).
			if err := approvableProfileAfterRevoke(ctx, tx, row, g.CreatedAt); err != nil {
				return err
			}
			if !strings.HasPrefix(g.Hash, canon.Prefix) {
				return nil
			}
			if err := profileGenNotBlocked(ctx, tx, p.NS, p.Name, g); err != nil {
				return err
			}
			if err := levelGrantsTx(ctx, tx, c, p.NS, p.Name, p.Gen, g.Spec, g.GrantHashes); err != nil {
				return err
			}
			return publishIfComplete(ctx, tx, c, p.NS, p.Name, p.Gen, g, "grant")
		})
		if err != nil {
			slog.WarnContext(ctx, "level grant on pending profile failed", "profile", p.NS+"/"+p.Name, "generation", p.Gen, "error", err)
		}
	}
}
