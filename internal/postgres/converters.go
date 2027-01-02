package postgres

import (
	"crypto/ed25519"
	"slices"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func parseUUID(value string) (uuid.UUID, error) {
	return uuid.Parse(value)
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func toAuthInstallation(row sqlc.RouterModelRouterInstallation) *auth.Installation {
	excluded := row.ExcludedModels
	if excluded == nil {
		excluded = []string{}
	}
	excludedProviders := row.ExcludedProviders
	if excludedProviders == nil {
		excludedProviders = []string{}
	}
	preferred := row.PreferredModels
	if preferred == nil {
		preferred = []string{}
	}
	allowed := row.AllowedModels
	if allowed == nil {
		allowed = []string{}
	}
	modelsWhenSubscriptionActive := []string{}
	modelsWhenSubscriptionInactive := []string{}
	if row.SubscriptionStateModelsEnabled {
		modelsWhenSubscriptionActive = catalogModelsExcept(row.ModelsExcludedWhenSubscriptionActive)
		modelsWhenSubscriptionInactive = catalogModelsExcept(row.ModelsExcludedWhenSubscriptionInactive)
	}
	fastModeModels := row.FastModeModels
	if fastModeModels == nil {
		fastModeModels = []string{}
	}
	overrides, err := flags.ParseOverrides(row.FlagOverrides)
	if err != nil {
		observability.Get().Error(
			"Failed to parse installation flag overrides; falling back to deployment defaults",
			"err", err,
			"installation_id", row.ID.String(),
			"external_id", row.ExternalID,
		)
		overrides = flags.Overrides{}
	}
	return &auth.Installation{
		ID:                               row.ID.String(),
		ExternalID:                       row.ExternalID,
		Name:                             row.Name,
		CreatedAt:                        timestampOrZero(row.CreatedAt),
		UpdatedAt:                        timestampOrZero(row.UpdatedAt),
		DeletedAt:                        timestampPtr(row.DeletedAt),
		CreatedBy:                        row.CreatedBy,
		PoolSubjectID:                    uuidString(row.PoolSubjectID),
		ExcludedModels:                   excluded,
		AllowedModels:                    allowed,
		ModelsWhenSubscriptionActive:     modelsWhenSubscriptionActive,
		ModelsWhenSubscriptionInactive:   modelsWhenSubscriptionInactive,
		SubscriptionStateModelsEnabled:   row.SubscriptionStateModelsEnabled,
		ExcludedProviders:                excludedProviders,
		PreferredProvider:                row.PreferredProvider,
		PreferredModels:                  preferred,
		FastModeModels:                   fastModeModels,
		RouteDecisionModelAliases:        routeDecisionModelAliases(row.RouteDecisionModelAliases),
		RouteRequestsPerMinute:           routeRequestsPerMinute(row.RouteRequestsPerMinute),
		RoutingQualityWeight:             row.RoutingQualityWeight,
		UsageBypassEnabled:               row.UsageBypassEnabled,
		UsageBypassThreshold:             row.UsageBypassThreshold,
		SubscriptionRoutingDisabled:      row.SubscriptionRoutingDisabled,
		PickedModelCreditFallbackEnabled: row.PickedModelCreditFallbackEnabled,
		WeaveCreditInferenceEnabled:      row.WeaveCreditInferenceEnabled,
		RoutingStrategy:                  router.Strategy(derefString(row.RoutingStrategy)),
		RoutingRolloutID:                 derefString(row.RoutingRolloutID),
		PolicyShadowStrategy:             router.Strategy(derefString(row.PolicyShadowStrategy)),
		PolicyDebugEnabled:               row.PolicyDebugEnabled,
		PolicyHeaderOverridesEnabled:     row.PolicyHeaderOverridesEnabled,
		PolicyRoutingIntent:              derefString(row.PolicyRoutingIntent),
		AITrainingAllowed:                row.AiTrainingAllowed,
		ByokEnabled:                      row.ByokEnabled,
		ContentCaptureMode:               row.ContentCaptureMode,
		HideTerminalSurfaces:             row.HideTerminalSurfaces,
		ServingReleaseHeadersEnabled:     row.ServingReleaseHeadersEnabled,
		ShowModelSelectionReasoning:      row.ShowModelSelectionReasoning,
		TrialCaptureEnabled:              row.TrialCaptureEnabled,
		TrialEnrollmentID:                derefString(uuidStringPtr(row.TrialEnrollmentID)),
		FirstRequestServedAt:             timestamptzPtr(row.FirstRequestServedAt),
		FlagOverrides:                    overrides,
	}
}

func toAuthAPIKey(row sqlc.RouterModelRouterAPIKey) *auth.APIKey {
	return &auth.APIKey{
		ID:                                row.ID.String(),
		InstallationID:                    row.InstallationID.String(),
		ExternalID:                        row.ExternalID,
		Name:                              row.Name,
		KeyPrefix:                         row.KeyPrefix,
		KeyHash:                           row.KeyHash,
		KeySuffix:                         row.KeySuffix,
		Scope:                             auth.APIKeyScope(row.Scope),
		AttributionKind:                   auth.AttributionKind(row.AttributionKind),
		AttributionLabel:                  derefString(row.AttributionLabel),
		CredentialSubjectID:               uuidString(row.CredentialSubjectID),
		Harness:                           derefString(row.Harness),
		LastUsedAt:                        timestampPtr(row.LastUsedAt),
		CreatedAt:                         timestampOrZero(row.CreatedAt),
		DeletedAt:                         timestampPtr(row.DeletedAt),
		CreatedBy:                         row.CreatedBy,
		PaidFallbackOnSubscriptionRefusal: row.PaidFallbackOnSubscriptionRefusal,
		IssuerPublicKey:                   issuerPublicKey(row),
	}
}

func issuerPublicKey(row sqlc.RouterModelRouterAPIKey) ed25519.PublicKey {
	if auth.APIKeyScope(row.Scope) != auth.ScopeSessionIssuer || len(row.PublicJwk) == 0 {
		return nil
	}
	key, _, _, err := auth.ParseSessionIssuerJWK(row.PublicJwk)
	if err != nil {
		return nil
	}
	return key
}

func timestampOrZero(t pgtype.Timestamp) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time
}

func timestampPtr(t pgtype.Timestamp) *time.Time {
	if !t.Valid {
		return nil
	}
	out := t.Time
	return &out
}

func optionalTimestamp(t *time.Time) pgtype.Timestamp {
	if t == nil {
		return pgtype.Timestamp{}
	}
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

func timestamptzPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	out := t.Time
	return &out
}

func stringPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func uuidOrNil(s string) pgtype.UUID {
	if s == "" {
		return pgtype.UUID{}
	}
	parsed, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func catalogModelsExcept(excluded []string) []string {
	models := make([]string, 0, len(catalog.Models))
	for _, model := range catalog.Models {
		if !slices.Contains(excluded, model.ID) {
			models = append(models, model.ID)
		}
	}
	return models
}
