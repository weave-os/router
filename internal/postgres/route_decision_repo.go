package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/sqlc"
)

func (r *SessionPinRepo) InsertRouteDecision(ctx context.Context, d sessionpin.RouteDecision, ttl time.Duration) error {
	replaces := pgtype.Timestamptz{}
	if !d.ReplacesTurnEndedAt.IsZero() {
		replaces = pgtype.Timestamptz{Time: d.ReplacesTurnEndedAt.UTC(), Valid: true}
	}
	return dbbudget.Queries(r.tx).InsertRouteDecision(ctx, sqlc.InsertRouteDecisionParams{
		RouteID: d.RouteID, InstallationID: d.InstallationID, SessionKey: d.SessionKey[:], PinRole: d.PinRole,
		HistoryTarget: string(d.Target), RoutingStrategy: string(d.Strategy),
		DecidedModel: d.DecidedModel, DecidedProvider: d.DecidedProvider, DecidedAt: pgtype.Timestamptz{Time: d.DecidedAt.UTC(), Valid: true},
		ReplacesTurnEndedAt: replaces, ReplacesServedModel: d.ReplacesServedModel,
		PriorServedModel: d.PriorServedModel, SessionEverSwitched: d.SessionEverSwitched,
		MessageCount: int32(min(d.MessageCount, int(^uint32(0)>>1))), CacheWriteTtlMs: d.CacheWriteTTL.Milliseconds(),
		Telemetry: d.Telemetry, TtlSeconds: ttl.Seconds(),
	})
}

func (r *SessionPinRepo) ConsumeRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) (sessionpin.RouteDecision, bool, error) {
	q := dbbudget.Queries(r.tx)
	row, err := q.ClaimRouteDecision(ctx, sqlc.ClaimRouteDecisionParams{RouteID: routeID, InstallationID: installationID})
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

func (r *SessionPinRepo) ReleaseRouteDecision(ctx context.Context, routeID, installationID uuid.UUID) error {
	return dbbudget.Queries(r.tx).ReleaseRouteDecision(ctx, sqlc.ReleaseRouteDecisionParams{RouteID: routeID, InstallationID: installationID})
}

func routeDecisionFromRow(row sqlc.RouterRouteDecision) sessionpin.RouteDecision {
	d := sessionpin.RouteDecision{
		RouteID: row.RouteID, InstallationID: row.InstallationID, PinRole: row.PinRole,
		Target: sessionpin.RouteDecisionTarget(row.HistoryTarget), Strategy: router.Strategy(row.RoutingStrategy),
		DecidedModel: row.DecidedModel, DecidedProvider: row.DecidedProvider, DecidedAt: row.DecidedAt.Time,
		ReplacesServedModel: row.ReplacesServedModel, PriorServedModel: row.PriorServedModel,
		SessionEverSwitched: row.SessionEverSwitched, MessageCount: int(row.MessageCount),
		CacheWriteTTL: time.Duration(row.CacheWriteTtlMs) * time.Millisecond, Telemetry: row.Telemetry,
	}
	copy(d.SessionKey[:], row.SessionKey)
	if row.ReplacesTurnEndedAt.Valid {
		d.ReplacesTurnEndedAt = row.ReplacesTurnEndedAt.Time
	}
	return d
}
