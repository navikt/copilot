package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
)

const testTeam = "team-b"

type fakeTeams struct {
	err      error
	mine     []string
	activity []string
	delay    time.Duration
}

func (f fakeTeams) GetGitHubTeams(context.Context) ([]bqstore.GitHubTeam, error) {
	time.Sleep(f.delay)
	return []bqstore.GitHubTeam{{Slug: "team-a", Name: "Team A"}, {Slug: "team-b", Name: "Team B"}}, f.err
}

func (f fakeTeams) GetRosterTeams(context.Context, string) ([]string, error) {
	time.Sleep(f.delay)
	return f.mine, f.err
}

type emailResolver struct{}

func (emailResolver) CanResolve(u *auth.User, _ *http.Request) bool { return u != nil }
func (emailResolver) Resolve(_ context.Context, u *auth.User, _ *http.Request) (*auth.ResolvedIdentity, error) {
	return &auth.ResolvedIdentity{GitHubUsername: strings.TrimSuffix(u.Email, "@nav.no"), Source: "test"}, nil
}

var testSchemaSeq atomic.Int64

func openProfileTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" && os.Getenv("COPILOT_API_REQUIRE_PG") == "1" {
		t.Fatal("COPILOT_API_REQUIRE_PG=1 needs TEST_DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	schema := fmt.Sprintf("profile_test_%d_%d", os.Getpid(), testSchemaSeq.Add(1))
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := pool.Exec(context.Background(), "CREATE SCHEMA "+ident); err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+ident+" CASCADE")
		pool.Close()
	})
	files, err := filepath.Glob(filepath.Join("..", "budget", "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no budget migrations found")
	}
	slices.Sort(files)
	for _, f := range files {
		sqlBytes, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(context.Background(), string(sqlBytes)); err != nil {
			t.Fatalf("migration %s: %v", filepath.Base(f), err)
		}
	}
	return pool
}

type profileEnv struct {
	t      *testing.T
	pool   *pgxpool.Pool
	h      *Handlers
	router http.Handler
}

func newProfileEnv(t *testing.T, pool *pgxpool.Pool) *profileEnv {
	t.Helper()
	h := NewHandlers(func(context.Context) (*pgxpool.Pool, error) { return pool, nil }, fakeTeams{mine: []string{testTeam}}, nil)
	mux := http.NewServeMux()
	chain := auth.NewIdentityResolverChain(emailResolver{})
	RegisterRoutes(mux, h, func(fn http.HandlerFunc) http.HandlerFunc { return auth.RequireResolvedIdentity(chain, fn) })
	return &profileEnv{t: t, pool: pool, h: h, router: mux}
}

func (e *profileEnv) do(method, path, login, body string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.User{Email: login + "@nav.no"}))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (e *profileEnv) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestRolesMatchMigrationCheck(t *testing.T) {
	pattern := filepath.Join("..", "budget", "migrations", "*.sql")
	files, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("glob migrations: %v", err)
	}
	if len(files) == 0 {
		t.Fatalf("no migrations found matching %s", pattern)
	}
	slices.Sort(files)
	re := regexp.MustCompile(`(?i)CHECK\s*\(\s*role\s+IN\s*\(([^)]+)\)\s*\)`)
	var lastList []byte
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read migration %s: %v", f, err)
		}
		if matches := re.FindAllSubmatch(raw, -1); len(matches) > 0 {
			lastList = matches[len(matches)-1][1]
		}
	}
	if lastList == nil {
		t.Fatalf("role CHECK constraint not found in %s", pattern)
	}
	valRe := regexp.MustCompile(`'([^']+)'`)
	matches := valRe.FindAllSubmatch(lastList, -1)
	var sqlRoles []string
	for _, vm := range matches {
		sqlRoles = append(sqlRoles, string(vm[1]))
	}
	got := slices.Clone(Roles)
	slices.Sort(sqlRoles)
	slices.Sort(got)
	if !slices.Equal(sqlRoles, got) {
		t.Fatalf("migration role CHECK %v != profile.Roles %v", sqlRoles, got)
	}
}

func TestProfileTeamsFromGitHub(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	code, out := e.do("GET", "/api/v1/copilot/profile/options", "ola", "")
	if teams := out["teams"].([]any); code != 200 || len(teams) != 2 || teams[0].(map[string]any)["id"] != "annet" || teams[1].(map[string]any)["name"] != "Team B" {
		t.Fatalf("options: %d %v", code, out)
	}
	for team, want := range map[string]int{"team-b": 200, "team-a": 400, "annet": 200, "nope": 400, "0b0d1c3e-1111-4222-8333-444455556666": 400} {
		if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"`+team+`","role":"utvikler"}`); code != want {
			t.Errorf("profile team %s: %d, want %d", team, code, want)
		}
	}
	// Two teams: no suggestion. Team source down: only «annet» accepted.
	e.h.SetTeams(fakeTeams{mine: []string{"team-a", "team-b"}})
	if _, out := e.do("GET", "/api/v1/copilot/profile", "kari", ""); out["suggestedTeamId"] != nil {
		t.Errorf("suggestion with two teams: %v", out)
	}
	e.h.SetTeams(fakeTeams{err: fmt.Errorf("bq down")})
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "kari", `{"teamId":"team-b","role":"utvikler"}`); code != 400 {
		t.Errorf("team source down must fail closed: %d", code)
	}
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "kari", `{"teamId":"annet","role":"utvikler"}`); code != 200 {
		t.Errorf("annet with team source down: %d", code)
	}
}

func TestProfileBodyStrict(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	ok := `{"teamId":"annet","role":"utvikler"}`
	for name, body := range map[string]string{
		"concatenated": ok + `{"teamId":"team-a","role":"leder"}`,
		"garbage":      ok + `xyz`,
		"oversized":    ok + strings.Repeat(" ", 9<<10) + "x",
	} {
		if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if e.count("SELECT count(*) FROM budget_profiles") != 0 {
		t.Error("a rejected body must not be saved")
	}
}

func TestProfileLeftTeamReadsAsAnnet(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"`+testTeam+`","role":"utvikler"}`); code != 200 {
		t.Fatalf("save profile: %d", code)
	}
	e.h.SetTeams(fakeTeams{activity: []string{"team-b"}})
	if code, out := e.do("GET", "/api/v1/copilot/profile", "ola", ""); code != 200 || out["teamId"] != "annet" || out["leftTeamId"] != "team-b" {
		t.Errorf("left team must read as annet: %d %v", code, out)
	}
}

func TestProfileNewRosterTeamNotInOrgList(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	e.h.SetTeams(fakeTeams{mine: []string{"team-ny"}}) // in the roster, not yet in the cached org list
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"team-ny","role":"utvikler"}`); code != 200 {
		t.Errorf("a roster team must be selectable before the org list catches up: %d", code)
	}
	if _, out := e.do("GET", "/api/v1/copilot/profile", "ola", ""); out["leftTeamId"] != nil {
		t.Errorf("a new roster team is not left: %v", out)
	}
}

func TestProfileTeamLookupsStayUnderBFFDeadline(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	const d = 300 * time.Millisecond
	e.h.SetTeams(fakeTeams{mine: []string{"team-b"}, delay: d})
	start := time.Now()
	if code, _ := e.do("GET", "/api/v1/copilot/profile/options", "ola", ""); code != 200 || time.Since(start) >= 2*d {
		t.Errorf("roster and names must load concurrently: %d in %v", code, time.Since(start))
	}
	start = time.Now()
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"team-b","role":"utvikler"}`); code != 200 || time.Since(start) >= 2*d {
		t.Errorf("validation must not wait for display names: %d in %v", code, time.Since(start))
	}
}

func TestProfileRoleOnlySaveDuringOutage(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"`+testTeam+`","role":"utvikler"}`); code != 200 {
		t.Fatalf("save profile: %d", code)
	}
	e.h.SetTeams(fakeTeams{err: fmt.Errorf("bq down")})
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"team-b","role":"leder"}`); code != 200 {
		t.Errorf("unchanged saved team must be accepted during an outage: %d", code)
	}
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"team-a","role":"leder"}`); code != 400 {
		t.Errorf("a changed team must still fail closed: %d", code)
	}
}

func TestProfileTeamSourceDownIsNotLeft(t *testing.T) {
	e := newProfileEnv(t, openProfileTestDB(t))
	if code, _ := e.do("PUT", "/api/v1/copilot/profile", "ola", `{"teamId":"`+testTeam+`","role":"utvikler"}`); code != 200 {
		t.Fatalf("save profile: %d", code)
	}
	e.h.SetTeams(fakeTeams{err: fmt.Errorf("bq down")})
	if code, out := e.do("GET", "/api/v1/copilot/profile", "ola", ""); code != 200 || out["teamId"] != "team-b" || out["leftTeamId"] != nil {
		t.Errorf("an outage must not say the user left: %d %v", code, out)
	}
}

func TestProfileStoreFailureLogsWarnWithoutLogin(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	h := NewHandlers(func(context.Context) (*pgxpool.Pool, error) { return nil, errors.New("connection refused") }, fakeTeams{mine: []string{testTeam}}, nil)
	mux := http.NewServeMux()
	RegisterRoutes(mux, h, func(fn http.HandlerFunc) http.HandlerFunc {
		return auth.RequireResolvedIdentity(auth.NewIdentityResolverChain(emailResolver{}), fn)
	})
	e := &profileEnv{t: t, h: h, router: mux}

	const login = "secret-login"
	for _, tc := range []struct{ method, body string }{
		{http.MethodGet, ""},
		{http.MethodPut, `{"teamId":"team-b","role":"utvikler"}`},
	} {
		logs.Reset()
		if code, _ := e.do(tc.method, "/api/v1/copilot/profile", login, tc.body); code != http.StatusServiceUnavailable {
			t.Fatalf("%s: status %d, want 503", tc.method, code)
		}
		out := logs.String()
		if !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, `"msg":"Profile store failed"`) || !strings.Contains(out, "connection refused") {
			t.Errorf("%s: missing WARN log: %s", tc.method, out)
		}
		if strings.Contains(out, login) {
			t.Errorf("%s: log contains the login: %s", tc.method, out)
		}
	}
}
