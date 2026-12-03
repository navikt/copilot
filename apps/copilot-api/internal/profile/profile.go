// Package profile manages the voluntary user profile (role and GitHub team)
// stored in budget_profiles.
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/navikt/copilot/apps/copilot-api/internal/api/httpx"
	"github.com/navikt/copilot/apps/copilot-api/internal/auth"
	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/problem"
)

const TeamOther = "annet"

var Roles = []string{"utvikler", "designer", "produkteier", "leder", "analytiker", "annet"}

// TeamSource lists GitHub org teams (owner decision on #2704: the charged team
// is a GitHub team slug, not Teamkatalogen). CachedBigQueryClient implements it.
type TeamSource interface {
	GetGitHubTeams(ctx context.Context) ([]bqstore.GitHubTeam, error)
	GetRosterTeams(ctx context.Context, login string) ([]string, error)
}

// PoolGetter returns a ready Postgres pool.
type PoolGetter func(ctx context.Context) (*pgxpool.Pool, error)

// RowQuerier is the minimal pgx interface needed by Read.
type RowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Profile struct {
	TeamID string `json:"teamId"`
	Role   string `json:"role"`
	Exists bool   `json:"exists"`
	// SuggestedTeamID is the caller's own GitHub team when they are in
	// exactly one; only set while no profile is stored.
	SuggestedTeamID string `json:"suggestedTeamId,omitempty"`
	// LeftTeamID is a saved team the caller is no longer in; TeamID is then «annet».
	LeftTeamID string `json:"leftTeamId,omitempty"`
}

type Handlers struct {
	pool  PoolGetter
	teams TeamSource // nil: only «annet» is selectable
	allow func(login string) bool
}

// NewHandlers builds the profile handlers. allow is an optional write rate limiter.
func NewHandlers(pool PoolGetter, teams TeamSource, allow func(login string) bool) *Handlers {
	return &Handlers{pool: pool, teams: teams, allow: allow}
}

// SetTeams replaces the team source.
func (h *Handlers) SetTeams(teams TeamSource) {
	h.teams = teams
}

// TeamSource returns the configured team source.
func (h *Handlers) TeamSource() TeamSource {
	return h.teams
}

// RegisterRoutes registers the /api/v1/copilot/profile routes. perUser must
// enforce resolved identity.
func RegisterRoutes(mux *http.ServeMux, h *Handlers, perUser func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/v1/copilot/profile/options", perUser(h.Wrap((*Handlers).HandleOptions)))
	mux.HandleFunc("GET /api/v1/copilot/profile", perUser(h.Wrap((*Handlers).HandleGet)))
	mux.HandleFunc("PUT /api/v1/copilot/profile", perUser(h.Wrap((*Handlers).HandlePut)))
}

func callerLogin(r *http.Request) (string, bool) {
	id, ok := auth.GetResolvedIdentity(r.Context())
	if !ok || id.GitHubUsername == "" {
		return "", false
	}
	return strings.ToLower(id.GitHubUsername), true
}

// Wrap answers 503 when the feature is not configured, extracts the resolved
// GitHub login, and applies the write rate limit.
func (h *Handlers) Wrap(next func(*Handlers, http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h == nil {
			problem.Respond(w, "budget_writes_unavailable", "Budget raises are not configured", http.StatusServiceUnavailable)
			return
		}
		login, ok := callerLogin(r)
		if !ok {
			problem.Respond(w, "unauthorized", "Caller identity could not be determined", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && h.allow != nil && !h.allow(login) {
			problem.Respond(w, "rate_limited", "Too many requests", http.StatusTooManyRequests)
			return
		}
		next(h, w, r, login)
	}
}

// dbUnavailable logs the operation and error only: never the login, which
// identifies the caller.
func dbUnavailable(w http.ResponseWriter, op string, err error) {
	slog.Warn("Profile store failed", "op", op, "error", err)
	problem.Respond(w, "budget_writes_unavailable", "Budget database unavailable", http.StatusServiceUnavailable)
}

func decodeStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		problem.Respond(w, "invalid_request", "Invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

// Teams is the caller's selectable list: their own GitHub teams plus
// «annet/ukjent». If the team source is down, only «annet» is offered and
// accepted (fails closed), and known is false: membership is unknown, which
// is not the same as having left a team.
func (h *Handlers) Teams(ctx context.Context, login string) (teams []bqstore.GitHubTeam, known bool) {
	teams = []bqstore.GitHubTeam{{Slug: TeamOther, Name: "Annet/ukjent"}}
	if h.teams == nil {
		return teams, false
	}
	// Names only label the list, so they load alongside the roster: two cold
	// 12 s queries in a row would pass the BFF's 15 s deadline.
	names := make(chan []bqstore.GitHubTeam, 1)
	go func() {
		all, err := h.teams.GetGitHubTeams(ctx)
		if err != nil {
			slog.Warn("GitHub team names unavailable for budget options", "error", err)
		}
		names <- all
	}()
	mine, known := h.myTeams(ctx, login)
	if !known {
		return teams, false
	}
	all := <-names
	for _, slug := range mine {
		name := slug
		if i := slices.IndexFunc(all, func(t bqstore.GitHubTeam) bool { return t.Slug == slug }); i >= 0 {
			name = all[i].Name
		}
		teams = append(teams, bqstore.GitHubTeam{Slug: slug, Name: name})
	}
	return teams, true
}

// myTeams reads the caller's roster teams; known is false when membership
// could not be read.
func (h *Handlers) myTeams(ctx context.Context, login string) (mine []string, known bool) {
	if h.teams == nil {
		return nil, false
	}
	mine, err := h.teams.GetRosterTeams(ctx, login)
	if err != nil {
		slog.Warn("User's GitHub teams unavailable for budget options", "error", err)
		return nil, false
	}
	return mine, true
}

// ValidTeam reports whether slug is selectable now, from the roster alone
// (display names are not needed to validate); known is false when membership
// could not be read (then only «annet» is valid).
func (h *Handlers) ValidTeam(ctx context.Context, login, slug string) (valid, known bool) {
	if slug == TeamOther {
		return true, true
	}
	mine, known := h.myTeams(ctx, login)
	return slices.Contains(mine, slug), known
}

func (h *Handlers) IsValidTeam(ctx context.Context, login, slug string) bool {
	ok, _ := h.ValidTeam(ctx, login, slug)
	return ok
}

func Read(ctx context.Context, q RowQuerier, login string) (Profile, error) {
	var p Profile
	err := q.QueryRow(ctx, "SELECT team_id, role FROM budget_profiles WHERE github_login = $1", login).Scan(&p.TeamID, &p.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, nil // missing row: defaults
	}
	p.Exists = err == nil
	return p, err
}

func (h *Handlers) HandleOptions(w http.ResponseWriter, r *http.Request, login string) {
	teams, _ := h.Teams(r.Context(), login)
	httpx.RespondJSON(w, map[string]any{
		"roles": Roles,
		"teams": teams,
	}, http.StatusOK)
}

func (h *Handlers) getPool(ctx context.Context) (*pgxpool.Pool, error) {
	if h.pool == nil {
		return nil, errors.New("profile database unavailable")
	}
	return h.pool(ctx)
}

func (h *Handlers) HandleGet(w http.ResponseWriter, r *http.Request, login string) {
	pool, err := h.getPool(r.Context())
	if err != nil {
		dbUnavailable(w, "get: pool", err)
		return
	}
	p, err := Read(r.Context(), pool, login)
	if err != nil {
		dbUnavailable(w, "get: read", err)
		return
	}
	if !p.Exists && h.teams != nil {
		if mine, err := h.teams.GetRosterTeams(r.Context(), login); err == nil && len(mine) == 1 && h.IsValidTeam(r.Context(), login, mine[0]) {
			p.SuggestedTeamID = mine[0]
		}
	}
	// Only a known membership can say the user left; an outage keeps the saved team.
	if p.Exists {
		if valid, known := h.ValidTeam(r.Context(), login, p.TeamID); !valid && known {
			p.LeftTeamID, p.TeamID = p.TeamID, TeamOther
		}
	}
	problem.NoCache(w)
	httpx.RespondJSON(w, p, http.StatusOK)
}

func (h *Handlers) HandlePut(w http.ResponseWriter, r *http.Request, login string) {
	var in struct {
		TeamID string `json:"teamId"`
		Role   string `json:"role"`
	}
	if !decodeStrict(w, r, &in) {
		return
	}
	pool, err := h.getPool(r.Context())
	if err != nil {
		dbUnavailable(w, "put: pool", err)
		return
	}
	valid, known := h.ValidTeam(r.Context(), login, in.TeamID)
	if !valid && !known {
		// Membership unavailable: keeping the saved team unchanged is allowed,
		// so a role-only save works during an outage.
		saved, err := Read(r.Context(), pool, login)
		if err != nil {
			dbUnavailable(w, "put: read saved", err)
			return
		}
		valid = saved.Exists && saved.TeamID == in.TeamID
	}
	if !valid || !slices.Contains(Roles, in.Role) {
		problem.Respond(w, "invalid_request", "Unknown team or role", http.StatusBadRequest)
		return
	}
	if _, err = pool.Exec(r.Context(), `INSERT INTO budget_profiles (github_login, team_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (github_login) DO UPDATE SET team_id = EXCLUDED.team_id, role = EXCLUDED.role, updated_at = now()`, login, in.TeamID, in.Role); err != nil {
		dbUnavailable(w, "put: upsert", err)
		return
	}
	httpx.RespondJSON(w, Profile{TeamID: in.TeamID, Role: in.Role, Exists: true}, http.StatusOK)
}
