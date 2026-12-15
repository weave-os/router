package postgres

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/sqlc"
)

func (r *SessionPinRepo) InsertRouteDecision(ctx context.Context, routeDecision sessionpin.RouteDecision, ttl time.Duration) error {
	return dbbudget.Queries(r.tx).InsertRouteDecision(ctx, sqlc.InsertRouteDecisionParams{
		RouteID: routeDecision.RouteID, InstallationID: routeDecision.InstallationID, SessionKey: routeDecision.SessionKey[:], PinRole: routeDecision.PinRole,
		HistoryTarget: string(routeDecision.Target), RoutingStrategy: string(routeDecision.Strategy),
		DecidedModel: routeDecision.DecidedModel, DecidedProvider: routeDecision.DecidedProvider, DecidedAt: pgtype.Timestamptz{Time: routeDecision.DecidedAt.UTC(), Valid: true},
		PriorServedModel: routeDecision.PriorServedModel, SessionEverSwitched: routeDecision.SessionEverSwitched,
		MessageCount: int32(min(routeDecision.MessageCount, math.MaxInt32)), CacheWriteTtlMs: routeDecision.CacheWriteTTL.Milliseconds(),
		Telemetry: routeDecision.Telemetry, ResponseScope: routeDecision.ResponseScope, TtlSeconds: ttl.Seconds(),
	})
}

func (r *SessionPinRepo) ConsumeRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) (sessionpin.RouteDecision, bool, error) {
	q := dbbudget.Queries(r.tx)
	row, err := q.ClaimRouteDecision(ctx, sqlc.ClaimRouteDecisionParams{RouteID: routeID, InstallationID: installationID, ClaimLeaseSeconds: sessionpin.RouteDecisionClaimLease.Seconds()})
	if err == nil {
		return routeDecisionFromRow(row), true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sessionpin.RouteDecision{}, false, err
	}
	owner, err := q.GetRouteDecisionInstallation(ctx, routeID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return sessionpin.RouteDecision{}, false, nil
	case err != nil:
		return sessionpin.RouteDecision{}, false, err
	case owner != installationID:
		return sessionpin.RouteDecision{}, false, sessionpin.ErrRouteDecisionInstallationMismatch
	}
	return sessionpin.RouteDecision{}, false, nil
}

func (r *SessionPinRepo) CompleteRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) error {
	return dbbudget.Queries(r.tx).MarkRouteDecisionCompleted(ctx, sqlc.MarkRouteDecisionCompletedParams{RouteID: routeID, InstallationID: installationID})
}

func (r *SessionPinRepo) ReleaseRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) error {
	return dbbudget.Queries(r.tx).ReleaseRouteDecision(ctx, sqlc.ReleaseRouteDecisionParams{RouteID: routeID, InstallationID: installationID})
}

func routeDecisionFromRow(row sqlc.RouterRouteDecision) sessionpin.RouteDecision {
	routeDecision := sessionpin.RouteDecision{
		RouteID: row.RouteID, InstallationID: row.InstallationID, PinRole: row.PinRole,
		Target: sessionpin.RouteDecisionTarget(row.HistoryTarget), Strategy: router.Strategy(row.RoutingStrategy),
		DecidedModel: row.DecidedModel, DecidedProvider: row.DecidedProvider, DecidedAt: row.DecidedAt.Time,
		PriorServedModel:    row.PriorServedModel,
		SessionEverSwitched: row.SessionEverSwitched, MessageCount: int(row.MessageCount),
		CacheWriteTTL: time.Duration(row.CacheWriteTtlMs) * time.Millisecond, Telemetry: row.Telemetry,
		ResponseScope: row.ResponseScope,
	}
	copy(routeDecision.SessionKey[:], row.SessionKey)
	return routeDecision
}
