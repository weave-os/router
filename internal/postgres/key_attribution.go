package postgres

import (
	"context"
	"errors"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var _ auth.APIKeyAttributionRepository = (*apiKeyRepo)(nil)

func (r *apiKeyRepo) UpdateAttribution(ctx context.Context, installationID, id string, attribution auth.APIKeyAttribution) (*auth.APIKey, auth.APIKeyAttribution, error) {
	installation, err := uuid.Parse(installationID)
	if err != nil {
		return nil, auth.APIKeyAttribution{}, err
	}
	keyID, err := uuid.Parse(id)
	if err != nil {
		return nil, auth.APIKeyAttribution{}, auth.ErrAPIKeyNotFound
	}
	row, err := dbbudget.Queries(r.tx).UpdateModelRouterAPIKeyAttribution(ctx, sqlc.UpdateModelRouterAPIKeyAttributionParams{
		ID: keyID, InstallationID: installation, AttributionKind: string(attribution.Kind), AttributionLabel: stringPtrOrNil(attribution.Label),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, auth.APIKeyAttribution{}, auth.ErrAPIKeyNotFound
	}
	if err != nil {
		return nil, auth.APIKeyAttribution{}, err
	}
	return toAuthAPIKey(sqlc.RouterModelRouterAPIKey{
		ID: row.ID, Name: row.Name, KeyPrefix: row.KeyPrefix, KeySuffix: row.KeySuffix, Scope: row.Scope,
		InstallationID: row.InstallationID, ExternalID: row.ExternalID, KeyHash: row.KeyHash,
		LastUsedAt: row.LastUsedAt, CreatedAt: row.CreatedAt, DeletedAt: row.DeletedAt, CreatedBy: row.CreatedBy,
		SpendCapUsdMicros: row.SpendCapUsdMicros, SpentUsdMicros: row.SpentUsdMicros,
		CredentialSubjectID: row.CredentialSubjectID, Harness: row.Harness, SharedSubscriptionAccess: row.SharedSubscriptionAccess,
		PaidFallbackOnSubscriptionRefusal: row.PaidFallbackOnSubscriptionRefusal, PublicJwk: row.PublicJwk,
		RetiredCredentialSubjectID: row.RetiredCredentialSubjectID, AttributionKind: row.AttributionKind, AttributionLabel: row.AttributionLabel,
	}), auth.APIKeyAttribution{Kind: auth.AttributionKind(row.OldKind), Label: derefString(row.OldLabel)}, nil
}
