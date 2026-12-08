package postgres

import (
	"context"
	"math"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
)

func routeRequestsPerMinute(stored *int32) *int {
	if stored == nil {
		return nil
	}
	perMinute := int(*stored)
	return &perMinute
}

func (r *installationRepo) UpdateRouteRequestsPerMinute(ctx context.Context, id string, perMinute *int) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return auth.ErrInstallationNotFound
	}
	var stored *int32
	if perMinute != nil {
		if *perMinute <= 0 || *perMinute > math.MaxInt32 {
			return auth.ErrInvalidRouteRequestsPerMinute
		}
		limit := int32(*perMinute)
		stored = &limit
	}
	rows, err := dbbudget.Queries(r.tx).UpdateModelRouterInstallationRouteRequestsPerMinute(ctx, sqlc.UpdateModelRouterInstallationRouteRequestsPerMinuteParams{
		ID:                     parsed,
		RouteRequestsPerMinute: stored,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}
