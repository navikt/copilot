package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/navikt/copilot/mcp-registry/internal/auth"
)

const (
	testAdminGroup = "00000000-0000-0000-0000-00000000a0a0"
	testWriterAZP  = "my-copilot-client-id"
)

// setupTestDB connects to TEST_DATABASE_URL and resets the schema. Skips when unset.
func setupTestDB(t *testing.T) *DB {
	t.Helper()
	testURL := os.Getenv("TEST_DATABASE_URL")
	if testURL == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := OpenDB(ctx, testURL)
	if err != nil {
		t.Fatalf("connecting to TEST_DATABASE_URL: %v", err)
	}
	t.Cleanup(db.Close)
	if _, err := db.pool.Exec(ctx, "DROP TABLE IF EXISTS registry_entries, registry_entry_versions, registry_audit, schema_migrations"); err != nil {
		t.Fatalf("resetting schema: %v", err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("running migrations: %v", err)
	}
	return db
}

func testMux(cfg *Config, db *DB, introspect auth.IntrospectFunc) *http.ServeMux {
	ref := &atomic.Pointer[DB]{}
	ref.Store(db)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/entries", MakeSubmitHandler(cfg, ref, introspect))
	mux.HandleFunc("POST /api/v1/entries/{name...}", MakeEntryActionHandler(cfg, ref, introspect))
	return mux
}

// testFakeIntrospect accepts "token-<user>" with NAVident <user> and azp
// testWriterAZP; users starting with "admin" are in testAdminGroup.
func testFakeIntrospect() auth.IntrospectFunc {
	return func(_ context.Context, token string) (*auth.IntrospectionResult, error) {
		user, ok := strings.CutPrefix(token, "token-")
		if !ok {
			return &auth.IntrospectionResult{Active: false}, nil
		}
		res := &auth.IntrospectionResult{Active: true, NAVident: user, Azp: testWriterAZP}
		if strings.HasPrefix(strings.ToLower(user), "admin") {
			res.Groups = []string{testAdminGroup}
		}
		return res, nil
	}
}

func sampleServerEntryJSON(name, desc string) string {
	return fmt.Sprintf(`{
		"name": %q,
		"description": %q,
		"version": "1.0.0",
		"owner": "team-registry",
		"remotes": [
			{"type": "streamable-http", "url": "https://mcp.example.com/api"}
		]
	}`, name, desc)
}

func TestStore_RealPostgres_LifecycleAndRequirements(t *testing.T) {
	store := setupTestDB(t)
	if store == nil {
		return
	}
	if err := store.CheckRegistryReadAccess(t.Context()); err != nil {
		t.Fatalf("checking read access on the empty registry: %v", err)
	}

	cfg := &Config{AdminGroupID: testAdminGroup, AllowedWriteAZP: []string{testWriterAZP}}
	introspect := testFakeIntrospect()
	mux := testMux(cfg, store, introspect)

	const serverName = "io.github.navikt/test-service"
	actor := "D100001"
	adminActor := "ADMIN1"

	// 1. Submit creates pending + audit row with actor and time
	t.Run("submit creates pending + audit row with actor and time", func(t *testing.T) {
		body := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(serverName, "Initial version"))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer token-"+actor)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
		}

		var resp map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal submit response: %v", err)
		}
		if resp["status"] != "pending" || resp["version"] != float64(1) {
			t.Fatalf("unexpected submit response: %+v", resp)
		}

		// Verify row in registry_entries
		var status string
		var version int
		var pendingVersion *int
		err := store.pool.QueryRow(t.Context(), `
			SELECT status, version, pending_version
			FROM registry_entries
			WHERE name = $1
		`, serverName).Scan(&status, &version, &pendingVersion)
		if err != nil {
			t.Fatalf("querying registry_entries: %v", err)
		}
		if status != "pending" || version != 1 || pendingVersion != nil {
			t.Fatalf("registry_entries = (status:%s, ver:%d, pending:%v), want (pending, 1, nil)", status, version, pendingVersion)
		}

		// Verify audit row
		var auditActor, auditAction, auditName string
		var auditVer int
		var auditAt time.Time
		err = store.pool.QueryRow(t.Context(), `
			SELECT actor, action, name, version, at
			FROM registry_audit
			WHERE name = $1 AND action = 'submit'
			ORDER BY id DESC LIMIT 1
		`, serverName).Scan(&auditActor, &auditAction, &auditName, &auditVer, &auditAt)
		if err != nil {
			t.Fatalf("querying registry_audit: %v", err)
		}
		if auditActor != actor || auditAction != "submit" || auditName != serverName || auditVer != 1 {
			t.Fatalf("audit row mismatch: actor=%s action=%s name=%s ver=%d", auditActor, auditAction, auditName, auditVer)
		}
		if time.Since(auditAt) > 1*time.Minute {
			t.Fatalf("audit timestamp %v is too old", auditAt)
		}
	})

	// 2. Approve makes it visible via the reader query
	t.Run("approve makes it visible via the reader query", func(t *testing.T) {
		// Before approval: reader query returns nothing for this entry
		entriesBefore, err := store.GetApprovedEntries(t.Context())
		if err != nil {
			t.Fatalf("GetApprovedEntries before approve: %v", err)
		}
		for _, e := range entriesBefore {
			if e.Name == serverName {
				t.Fatalf("entry %s should not be visible before approval", serverName)
			}
		}

		// Approve non-pending version (e.g. version 2) returns 409
		reqBadVer := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/approve", strings.NewReader(`{"version": 2}`))
		reqBadVer.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqBadVer.Header.Set("Content-Type", "application/json")
		recBadVer := httptest.NewRecorder()
		mux.ServeHTTP(recBadVer, reqBadVer)
		if recBadVer.Code != http.StatusConflict {
			t.Fatalf("expected status 409 when approving non-pending version 2, got %d", recBadVer.Code)
		}

		// Approve version 1 as admin
		approveBody := `{"version": 1}`
		req := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/approve", strings.NewReader(approveBody))
		req.Header.Set("Authorization", "Bearer token-"+adminActor)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected status 200 on approve, got %d: %s", rec.Code, rec.Body.String())
		}

		// Re-approving version 1 (which is now approved, not pending) returns 409
		recReApprove := httptest.NewRecorder()
		reqReApprove := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/approve", strings.NewReader(approveBody))
		reqReApprove.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqReApprove.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(recReApprove, reqReApprove)
		if recReApprove.Code != http.StatusConflict {
			t.Fatalf("expected status 409 on re-approving already approved version, got %d", recReApprove.Code)
		}

		// Reader query now sees the entry
		entriesAfter, err := store.GetApprovedEntries(t.Context())
		if err != nil {
			t.Fatalf("GetApprovedEntries after approve: %v", err)
		}
		var found bool
		for _, e := range entriesAfter {
			if e.Name == serverName {
				found = true
				if !strings.Contains(string(e.Entry), "Initial version") {
					t.Fatalf("reader saw unexpected entry content: %s", string(e.Entry))
				}
			}
		}
		if !found {
			t.Fatalf("entry %s not found in reader query after approval", serverName)
		}
	})

	// 3. Resubmit of an approved name keeps the approved entry served
	t.Run("resubmit of an approved name keeps the approved entry served", func(t *testing.T) {
		v2Body := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(serverName, "Second version with changes"))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(v2Body))
		req.Header.Set("Authorization", "Bearer token-"+actor)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected status 201 on resubmit, got %d: %s", rec.Code, rec.Body.String())
		}

		var resp map[string]interface{}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp["version"] != float64(2) {
			t.Fatalf("expected version 2 on resubmit, got %v", resp["version"])
		}

		// Verify registry_entries state: status is approved, version is still 1, pending_version is 2
		var status string
		var version int
		var pendingVer *int
		err := store.pool.QueryRow(t.Context(), `
			SELECT status, version, pending_version
			FROM registry_entries
			WHERE name = $1
		`, serverName).Scan(&status, &version, &pendingVer)
		if err != nil {
			t.Fatalf("querying registry_entries: %v", err)
		}
		if status != "approved" || version != 1 || pendingVer == nil || *pendingVer != 2 {
			t.Fatalf("registry_entries = (%s, ver %d, pending %v), want (approved, 1, 2)", status, version, pendingVer)
		}

		// Reader query MUST still return version 1
		entries, err := store.GetApprovedEntries(t.Context())
		if err != nil {
			t.Fatalf("GetApprovedEntries during pending resubmit: %v", err)
		}
		var foundApprovedV1 bool
		for _, e := range entries {
			if e.Name == serverName {
				foundApprovedV1 = true
				if !strings.Contains(string(e.Entry), "Initial version") {
					t.Fatalf("reader served pending version instead of approved version: %s", string(e.Entry))
				}
			}
		}
		if !foundApprovedV1 {
			t.Fatalf("approved entry was unexpectedly removed from reader query")
		}
	})

	// 4. Reject needs reason and only pending version can be rejected
	t.Run("reject needs reason and only pending version can be rejected", func(t *testing.T) {
		// Reject without reason
		reqNoReason := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/reject", strings.NewReader(`{"version": 2}`))
		reqNoReason.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqNoReason.Header.Set("Content-Type", "application/json")
		recNoReason := httptest.NewRecorder()
		mux.ServeHTTP(recNoReason, reqNoReason)

		if recNoReason.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when reason is missing, got %d: %s", recNoReason.Code, recNoReason.Body.String())
		}

		// Reject with empty whitespace reason
		reqEmptyReason := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/reject", strings.NewReader(`{"version": 2, "reason": "   "}`))
		reqEmptyReason.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqEmptyReason.Header.Set("Content-Type", "application/json")
		recEmptyReason := httptest.NewRecorder()
		mux.ServeHTTP(recEmptyReason, reqEmptyReason)

		if recEmptyReason.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when reason is whitespace, got %d: %s", recEmptyReason.Code, recEmptyReason.Body.String())
		}

		// Reject already approved version 1: must return 409 with message that revocation comes later
		reqRejectApproved := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/reject", strings.NewReader(`{"version": 1, "reason": "revocation"}`))
		reqRejectApproved.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqRejectApproved.Header.Set("Content-Type", "application/json")
		recRejectApproved := httptest.NewRecorder()
		mux.ServeHTTP(recRejectApproved, reqRejectApproved)

		if recRejectApproved.Code != http.StatusConflict {
			t.Fatalf("expected 409 when rejecting already approved version, got %d: %s", recRejectApproved.Code, recRejectApproved.Body.String())
		}
		if !strings.Contains(recRejectApproved.Body.String(), "revocation comes later") {
			t.Fatalf("expected 409 body to mention revocation comes later, got: %s", recRejectApproved.Body.String())
		}

		// Reject non-pending version (e.g. version 99)
		reqRejectNonPending := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/reject", strings.NewReader(`{"version": 99, "reason": "invalid"}`))
		reqRejectNonPending.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqRejectNonPending.Header.Set("Content-Type", "application/json")
		recRejectNonPending := httptest.NewRecorder()
		mux.ServeHTTP(recRejectNonPending, reqRejectNonPending)

		if recRejectNonPending.Code != http.StatusConflict {
			t.Fatalf("expected 409 when rejecting non-pending version, got %d", recRejectNonPending.Code)
		}

		// Reject with valid reason for pending version 2
		validReject := `{"version": 2, "reason": "Requires documentation update before approval"}`
		reqValid := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/reject", strings.NewReader(validReject))
		reqValid.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqValid.Header.Set("Content-Type", "application/json")
		recValid := httptest.NewRecorder()
		mux.ServeHTTP(recValid, reqValid)

		if recValid.Code != http.StatusOK {
			t.Fatalf("expected 200 on valid reject, got %d: %s", recValid.Code, recValid.Body.String())
		}

		// Verify audit row for reject contains reason
		var auditReason string
		err := store.pool.QueryRow(t.Context(), `
			SELECT reason
			FROM registry_audit
			WHERE name = $1 AND action = 'reject' AND version = 2
			ORDER BY id DESC LIMIT 1
		`, serverName).Scan(&auditReason)
		if err != nil {
			t.Fatalf("querying reject audit row: %v", err)
		}
		if auditReason != "Requires documentation update before approval" {
			t.Fatalf("audit reason = %q, want 'Requires documentation update before approval'", auditReason)
		}

		// Verify pending_version was cleared in registry_entries
		var pendingVer *int
		err = store.pool.QueryRow(t.Context(), `
			SELECT pending_version FROM registry_entries WHERE name = $1
		`, serverName).Scan(&pendingVer)
		if err != nil {
			t.Fatalf("querying pending_version: %v", err)
		}
		if pendingVer != nil {
			t.Fatalf("expected pending_version to be nil after rejection, got %v", *pendingVer)
		}
	})

	// 5. Ownership: submit for existing name allowed only from original submitter or admin
	t.Run("ownership: submit for existing name allowed only from original submitter or admin", func(t *testing.T) {
		const ownedName = "io.github.navikt/ownership-service"
		originalOwner := "O100001"
		otherUser := "O200002"

		// Original user submits version 1 -> 201
		bodyV1 := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(ownedName, "v1 by owner"))
		reqV1 := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(bodyV1))
		reqV1.Header.Set("Authorization", "Bearer token-"+originalOwner)
		reqV1.Header.Set("Content-Type", "application/json")
		recV1 := httptest.NewRecorder()
		mux.ServeHTTP(recV1, reqV1)
		if recV1.Code != http.StatusCreated {
			t.Fatalf("expected 201 for original submitter v1, got %d: %s", recV1.Code, recV1.Body.String())
		}

		// Another user submits v2 -> 403 Forbidden
		bodyV2 := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(ownedName, "v2 by other user"))
		reqOther := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(bodyV2))
		reqOther.Header.Set("Authorization", "Bearer token-"+otherUser)
		reqOther.Header.Set("Content-Type", "application/json")
		recOther := httptest.NewRecorder()
		mux.ServeHTTP(recOther, reqOther)
		if recOther.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for unauthorized resubmit by other user, got %d: %s", recOther.Code, recOther.Body.String())
		}

		// Original user submits v2 -> 201 Created
		reqOwnerV2 := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(bodyV2))
		reqOwnerV2.Header.Set("Authorization", "Bearer token-"+originalOwner)
		reqOwnerV2.Header.Set("Content-Type", "application/json")
		recOwnerV2 := httptest.NewRecorder()
		mux.ServeHTTP(recOwnerV2, reqOwnerV2)
		if recOwnerV2.Code != http.StatusCreated {
			t.Fatalf("expected 201 for original submitter v2, got %d: %s", recOwnerV2.Code, recOwnerV2.Body.String())
		}

		// Admin submits v3 -> 201 Created
		bodyV3 := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(ownedName, "v3 by admin"))
		reqAdmin := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(bodyV3))
		reqAdmin.Header.Set("Authorization", "Bearer token-"+adminActor)
		reqAdmin.Header.Set("Content-Type", "application/json")
		recAdmin := httptest.NewRecorder()
		mux.ServeHTTP(recAdmin, reqAdmin)
		if recAdmin.Code != http.StatusCreated {
			t.Fatalf("expected 201 for admin resubmit, got %d: %s", recAdmin.Code, recAdmin.Body.String())
		}
	})

	// 6. Non-admin approve is 403
	t.Run("non-admin approve is 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/approve", strings.NewReader(`{"version": 1}`))
		req.Header.Set("Authorization", "Bearer token-"+actor) // not in the admin group
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-admin approve, got %d: %s", rec.Code, rec.Body.String())
		}

		// Also check reject by non-admin is 403
		rejReq := httptest.NewRequest(http.MethodPost, "/api/v1/entries/"+serverName+"/reject", strings.NewReader(`{"version": 1, "reason": "fail"}`))
		rejReq.Header.Set("Authorization", "Bearer token-"+actor)
		rejReq.Header.Set("Content-Type", "application/json")
		rejRec := httptest.NewRecorder()

		mux.ServeHTTP(rejRec, rejReq)

		if rejRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-admin reject, got %d: %s", rejRec.Code, rejRec.Body.String())
		}
	})

	// 7. 11th submit within an hour is 429
	t.Run("11th submit within an hour is 429", func(t *testing.T) {
		rateLimitActor := "S100001"

		for i := 1; i <= 10; i++ {
			entryName := fmt.Sprintf("io.github.navikt/rate-limit-test-%d", i)
			body := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(entryName, "Burst test"))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer token-"+rateLimitActor)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusCreated {
				t.Fatalf("submit #%d expected 201, got %d: %s", i, rec.Code, rec.Body.String())
			}
		}

		// 11th submit must be 429
		entryName11 := "io.github.navikt/rate-limit-test-11"
		body11 := fmt.Sprintf(`{"entry": %s}`, sampleServerEntryJSON(entryName11, "11th submit"))
		req11 := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(body11))
		req11.Header.Set("Authorization", "Bearer token-"+rateLimitActor)
		req11.Header.Set("Content-Type", "application/json")
		rec11 := httptest.NewRecorder()

		mux.ServeHTTP(rec11, req11)

		if rec11.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 11th submit to return 429, got %d: %s", rec11.Code, rec11.Body.String())
		}
	})

	// 8. Internal host rejected with 400
	t.Run("internal host rejected with 400", func(t *testing.T) {
		badHosts := []string{
			"https://my-service.intern.nav.no/api",
			"https://my-service.intern.dev.nav.no/api",
			"https://my-service.svc.cluster.local/api",
			"https://my-service.adeo.no/api",
			"https://localhost:8080/api",
			"https://127.0.0.1:8080/api",
			"https://[::1]:8080/api",
			"http://external.example.com/api", // non-https
		}

		for _, badURL := range badHosts {
			entryJSON := fmt.Sprintf(`{
				"name": "io.github.navikt/bad-host-test",
				"description": "Test entry",
				"version": "1.0.0",
				"owner": "team-test",
				"remotes": [{"type": "streamable-http", "url": %q}]
			}`, badURL)
			body := fmt.Sprintf(`{"entry": %s}`, entryJSON)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/entries", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer token-"+actor)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("expected 400 for bad URL %q, got %d: %s", badURL, rec.Code, rec.Body.String())
			}
		}
	})
}

func TestMigrate_ConcurrentReplicas(t *testing.T) {
	db := setupTestDB(t)
	if _, err := db.pool.Exec(context.Background(), "DROP TABLE IF EXISTS registry_entries, registry_entry_versions, registry_audit, schema_migrations"); err != nil {
		t.Fatalf("resetting schema: %v", err)
	}
	errs := make(chan error, 4)
	for range 4 {
		go func() { errs <- db.Migrate(context.Background()) }()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Migrate: %v", err)
		}
	}
}

// TestMigrate_WaitsForAdvisoryLock holds the migration lock in a transaction
// and checks that Migrate blocks until it is released.
func TestMigrate_WaitsForAdvisoryLock(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLockKey); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- db.Migrate(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("Migrate returned while the lock was held: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Migrate after unlock: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Migrate did not return after the lock was released")
	}
}

func TestSubmit_AuditsSupersededUnapprovedVersion(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	entry := []byte(`{"name":"io.github.navikt/p","description":"d","version":"1","owner":"team","remotes":[{"type":"sse","url":"https://mcp.example.com"}]}`)
	name := "io.github.navikt/p"
	for range 2 { // v1 pending, then v2 replaces it before approval
		if _, err := db.Submit(ctx, "a", entry, name, false); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	if err := db.pool.QueryRow(ctx, "SELECT version FROM registry_audit WHERE action = 'supersede' AND name = $1", name).Scan(&version); err != nil {
		t.Fatalf("no supersede audit row: %v", err)
	}
	if version != 1 {
		t.Fatalf("superseded version = %d, want 1", version)
	}
}

func TestSubmit_AuditsSupersededPendingVersion(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	entry := []byte(`{"name":"io.github.navikt/s","description":"d","version":"1","owner":"team","remotes":[{"type":"sse","url":"https://mcp.example.com"}]}`)
	name := "io.github.navikt/s"
	if _, err := db.Submit(ctx, "a", entry, name, false); err != nil {
		t.Fatal(err)
	}
	if err := db.Approve(ctx, "admin", name, 1); err != nil {
		t.Fatal(err)
	}
	for range 2 { // v2 pending, then v3 supersedes it
		if _, err := db.Submit(ctx, "a", entry, name, false); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	if err := db.pool.QueryRow(ctx, "SELECT version FROM registry_audit WHERE action = 'supersede' AND name = $1", name).Scan(&version); err != nil {
		t.Fatalf("no supersede audit row: %v", err)
	}
	if version != 2 {
		t.Fatalf("superseded version = %d, want 2", version)
	}
}

func TestPurgeExpired_RetentionKeepsOwnership(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	entry := []byte(`{"name":"io.github.navikt/r","description":"d","version":"1","owner":"team","remotes":[{"type":"sse","url":"https://mcp.example.com"}]}`)
	name := "io.github.navikt/r"
	if _, err := db.Submit(ctx, "A111111", entry, name, false); err != nil {
		t.Fatal(err)
	}
	// Age everything past retention, then add one fresh audit row.
	if _, err := db.pool.Exec(ctx, "UPDATE registry_audit SET at = now() - INTERVAL '91 days'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, "UPDATE registry_entry_versions SET submitted_at = now() - INTERVAL '91 days'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, "INSERT INTO registry_audit (actor, action, name) VALUES ('A222222', 'submit', 'x')"); err != nil {
		t.Fatal(err)
	}
	if err := db.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	var audits, submitters int
	if err := db.pool.QueryRow(ctx, "SELECT COUNT(*) FROM registry_audit").Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(ctx, "SELECT COUNT(submitted_by) FROM registry_entry_versions").Scan(&submitters); err != nil {
		t.Fatal(err)
	}
	if audits != 1 || submitters != 0 {
		t.Fatalf("after purge: %d audit rows (want 1), %d submitters (want 0)", audits, submitters)
	}
	// Ownership survives retention: another user is still refused, the owner is not.
	if _, err := db.Submit(ctx, "A333333", entry, name, false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other user after purge: err = %v, want ErrForbidden", err)
	}
	if _, err := db.Submit(ctx, "A111111", entry, name, false); err != nil {
		t.Fatalf("owner after purge: %v", err)
	}
}

func TestMigration002_DropsEmailActors(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	sql, err := migrationFS.ReadFile("migrations/002_navident_retention.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `
		INSERT INTO registry_audit (actor, action, name) VALUES ('u@nav.no', 'submit', 'n'), ('A1', 'submit', 'n');
		INSERT INTO registry_entry_versions (name, version, entry, submitted_by) VALUES ('n', 1, '{}', 'u@nav.no');
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, string(sql)); err != nil { // idempotent rerun
		t.Fatal(err)
	}
	var emails int
	if err := db.pool.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM registry_audit WHERE actor LIKE '%@%') + (SELECT COUNT(*) FROM registry_entry_versions WHERE submitted_by LIKE '%@%')`).Scan(&emails); err != nil {
		t.Fatal(err)
	}
	if emails != 0 {
		t.Fatalf("%d email actors left", emails)
	}
}

func TestPgEnvDSN(t *testing.T) {
	keys := []string{"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGSSLMODE", "PGSSLCERT", "PGSSLKEY", "PGSSLROOTCERT"}
	clearEnv := func(t *testing.T, prefix string) {
		t.Helper()
		for _, k := range keys {
			t.Setenv(prefix+k, "")
		}
	}

	t.Run("skips empty vars", func(t *testing.T) {
		clearEnv(t, "READWRITE_")
		if got := PGEnvDSN("READWRITE_"); got != "" {
			t.Fatalf("got %q, want empty string", got)
		}
		t.Setenv("READWRITE_PGHOST", "127.0.0.1")
		t.Setenv("READWRITE_PGUSER", "rw")
		want := "host='127.0.0.1' user='rw'"
		if got := PGEnvDSN("READWRITE_"); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("all keys and quoting", func(t *testing.T) {
		clearEnv(t, "READWRITE_")
		t.Setenv("READWRITE_PGHOST", "db.local")
		t.Setenv("READWRITE_PGPORT", "5432")
		t.Setenv("READWRITE_PGDATABASE", `app's\db`)
		t.Setenv("READWRITE_PGUSER", `user\name'1`)
		t.Setenv("READWRITE_PGSSLMODE", "verify-full")
		t.Setenv("READWRITE_PGSSLCERT", `/tmp/a'b\c.crt`)
		t.Setenv("READWRITE_PGSSLKEY", "/tmp/client.key")
		t.Setenv("READWRITE_PGSSLROOTCERT", "/tmp/ca.crt")

		got := PGEnvDSN("READWRITE_")
		want := `host='db.local' port='5432' dbname='app\'s\\db' user='user\\name\'1' sslmode='verify-full' sslcert='/tmp/a\'b\\c.crt' sslkey='/tmp/client.key' sslrootcert='/tmp/ca.crt'`
		if got != want {
			t.Fatalf("got  %q\nwant %q", got, want)
		}
	})

	t.Run("pgxpool parses quoted DSN", func(t *testing.T) {
		clearEnv(t, "READWRITE_")
		t.Setenv("READWRITE_PGHOST", "db.local")
		t.Setenv("READWRITE_PGPORT", "5432")
		t.Setenv("READWRITE_PGDATABASE", `app's\db`)
		t.Setenv("READWRITE_PGUSER", `user\name'1`)
		t.Setenv("READWRITE_PGSSLMODE", "disable")

		dsn := PGEnvDSN("READWRITE_")
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("ParseConfig(%q): %v", dsn, err)
		}
		if cfg.ConnConfig.Database != `app's\db` || cfg.ConnConfig.User != `user\name'1` {
			t.Fatalf("parsed db=%q user=%q, want app's\\db and user\\name'1", cfg.ConnConfig.Database, cfg.ConnConfig.User)
		}
	})
}
