package postgres

import (
	"context"
	"encoding/json"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
)

func routeDecisionModelAliases(raw []byte) map[string]string {
	var aliases map[string]string
	if len(raw) == 0 || json.Unmarshal(raw, &aliases) != nil || len(aliases) == 0 {
		return nil
	}
	return aliases
}

func (r *installationRepo) UpdateRouteDecisionModelAliases(ctx context.Context, externalID, id string, aliases map[string]string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	encoded, err := marshalModelAliases(aliases)
	if err != nil {
		return err
	}
	rows, err := dbbudget.Queries(r.tx).UpdateModelRouterInstallationRouteDecisionModelAliases(ctx, sqlc.UpdateModelRouterInstallationRouteDecisionModelAliasesParams{
		ID:                        parsed,
		ExternalID:                externalID,
		RouteDecisionModelAliases: encoded,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}
