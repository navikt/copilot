// Package admin serves the admin-only cost insight under /api/v1/admin/.
// The router in package main mounts these behind auth.RequireAdmin.
package admin

import (
	"context"

	bqstore "github.com/navikt/copilot/apps/copilot-api/internal/bigquery"
	"github.com/navikt/copilot/apps/copilot-api/internal/budget"
	"github.com/navikt/copilot/apps/copilot-api/internal/cache"
	"github.com/navikt/copilot/apps/copilot-api/internal/github"
)

// Handlers serves the BigQuery-backed /api/v1/admin/ endpoints.
type Handlers struct {
	bqClient     bqstore.BigQueryQuerier
	budgetClient budget.GlobalBudgetGetter
	seatReport   *SeatReport
}

// Deps are the dependencies of Handlers. Leave Budget a nil interface (never
// a typed nil) when there is no budget client.
type Deps struct {
	BQ         bqstore.BigQueryQuerier
	Budget     budget.GlobalBudgetGetter
	SeatReport *SeatReport
}

type SeatReport struct {
	ListSeats   func(context.Context) ([]github.SeatListing, error)
	GetActivity func(context.Context) (*bqstore.SeatActivity, error)
	Cache       *cache.Cache
}

// New returns the handlers for the given dependencies.
func New(d Deps) *Handlers {
	return &Handlers{bqClient: d.BQ, budgetClient: d.Budget, seatReport: d.SeatReport}
}
