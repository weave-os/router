package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type Repository struct {
	Installations             auth.InstallationRepository
	APIKeys                   auth.APIKeyRepository
	FirstRoutedPromptClaimer  conversation.FirstRoutedPromptClaimer
	ExternalAPIKeys           auth.ExternalAPIKeyRepository
	Users                     auth.UserRepository
	ClusterModelLists         auth.ClusterModelListRepository
	UserClusterModelLists     auth.UserClusterModelListRepository
	BlindExperiments          auth.BlindExperimentRepository
	BlindExperimentSessions   auth.BlindExperimentSessionRepository
	RoutingPolicies           auth.RoutingPolicyRepository
	SubscriptionAccounts      auth.SubscriptionAccountRepository
	Telemetry                 *TelemetryRepo
	Feedback                  *FeedbackRepo
	Analytics                 *AnalyticsRepo
	Usage                     *UsageRepo
	FlagDefinitions           *FlagDefinitionRepo
	GlobalAutomaticExclusions *GlobalAutomaticExclusionRepo
}

func NewRepository(tx sqlc.DBTX, encryptor auth.Encryptor) *Repository {
	apiKeys := &apiKeyRepo{tx: tx}
	return &Repository{
		Installations:             &installationRepo{tx: tx},
		APIKeys:                   apiKeys,
		FirstRoutedPromptClaimer:  apiKeys,
		ExternalAPIKeys:           NewExternalAPIKeyRepo(tx, encryptor),
		Users:                     NewUserRepository(tx),
		ClusterModelLists:         NewClusterModelListRepo(tx),
		UserClusterModelLists:     NewUserClusterModelListRepo(tx),
		BlindExperiments:          NewBlindExperimentRepo(tx),
		BlindExperimentSessions:   NewBlindExperimentSessionRepo(tx),
		RoutingPolicies:           NewRoutingPolicyRepo(tx),
		SubscriptionAccounts:      NewSubscriptionAccountRepo(tx),
		Telemetry:                 NewTelemetryRepo(tx),
		Feedback:                  NewFeedbackRepo(tx),
		Analytics:                 NewAnalyticsRepo(tx),
		Usage:                     NewUsageRepo(tx),
		FlagDefinitions:           NewFlagDefinitionRepo(tx),
		GlobalAutomaticExclusions: NewGlobalAutomaticExclusionRepo(tx),
	}
}

type installationRepo struct {
	tx sqlc.DBTX
}

func (r *installationRepo) Create(ctx context.Context, params auth.CreateInstallationParams) (*auth.Installation, error) {
	q := dbbudget.Queries(r.tx)
	row, err := q.CreateModelRouterInstallation(ctx, sqlc.CreateModelRouterInstallationParams{
		ExternalID: params.ExternalID,
		Name:       params.Name,
		CreatedBy:  params.CreatedBy,
	})
	if err != nil {
		return nil, err
	}
	return toAuthInstallation(row), nil
}

func (r *installationRepo) Get(ctx context.Context, externalID, id string) (*auth.Installation, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.GetModelRouterInstallation(ctx, sqlc.GetModelRouterInstallationParams{
		ID:         parsed,
		ExternalID: externalID,
	})
	if err != nil {
		return nil, err
	}
	return toAuthInstallation(row), nil
}

func (r *installationRepo) ListForExternalID(ctx context.Context, externalID string) ([]*auth.Installation, error) {
	q := dbbudget.Queries(r.tx)
	rows, err := q.ListModelRouterInstallationsForExternalID(ctx, externalID)
	if err != nil {
		return nil, err
	}
	out := make([]*auth.Installation, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAuthInstallation(row))
	}
	return out, nil
}

func (r *installationRepo) SoftDelete(ctx context.Context, externalID, id string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	return q.SoftDeleteModelRouterInstallation(ctx, sqlc.SoftDeleteModelRouterInstallationParams{
		ID:         parsed,
		ExternalID: externalID,
	})
}

func (r *installationRepo) MarkFirstRequestServed(ctx context.Context, id string) (bool, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return false, err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.MarkModelRouterInstallationFirstRequestServed(ctx, parsed)
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

func (r *installationRepo) UpdateFastModeModels(ctx context.Context, externalID, id string, models []string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	if models == nil {
		models = []string{}
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationFastModeModels(ctx, sqlc.UpdateModelRouterInstallationFastModeModelsParams{
		ID:             parsed,
		ExternalID:     externalID,
		FastModeModels: models,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateExcludedModels(ctx context.Context, externalID, id string, models []string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	if models == nil {
		models = []string{}
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationExcludedModels(ctx, sqlc.UpdateModelRouterInstallationExcludedModelsParams{
		ID:             parsed,
		ExternalID:     externalID,
		ExcludedModels: models,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateAllowedModels(ctx context.Context, externalID, id string, models []string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	if models == nil {
		models = []string{}
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationAllowedModels(ctx, sqlc.UpdateModelRouterInstallationAllowedModelsParams{
		ID:            parsed,
		ExternalID:    externalID,
		AllowedModels: models,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateExcludedProviders(ctx context.Context, externalID, id string, providerNames []string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	if providerNames == nil {
		providerNames = []string{}
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationExcludedProviders(ctx, sqlc.UpdateModelRouterInstallationExcludedProvidersParams{
		ID:                parsed,
		ExternalID:        externalID,
		ExcludedProviders: providerNames,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdatePreferredProvider(ctx context.Context, externalID, id string, provider string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationPreferredProvider(ctx, sqlc.UpdateModelRouterInstallationPreferredProviderParams{
		ID:                parsed,
		ExternalID:        externalID,
		PreferredProvider: provider,
	})
	if err != nil {
		return err
	}
	if rows > 0 {
		return nil
	}
	_, err = q.GetModelRouterInstallation(ctx, sqlc.GetModelRouterInstallationParams{ID: parsed, ExternalID: externalID})
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrInstallationNotFound
	}
	if err != nil {
		return err
	}
	return auth.ErrPreferredProviderExcluded
}

func (r *installationRepo) UpdateRoutingPreference(ctx context.Context, externalID, id string, qualityWeight *float64) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationRoutingPreference(ctx, sqlc.UpdateModelRouterInstallationRoutingPreferenceParams{
		ID:                   parsed,
		ExternalID:           externalID,
		RoutingQualityWeight: qualityWeight,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateUsageBypass(ctx context.Context, externalID, id string, enabled bool, threshold *float64) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationUsageBypass(ctx, sqlc.UpdateModelRouterInstallationUsageBypassParams{
		ID:                   parsed,
		ExternalID:           externalID,
		UsageBypassEnabled:   enabled,
		UsageBypassThreshold: threshold,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateSubscriptionRoutingDisabled(ctx context.Context, externalID, id string, disabled bool) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationSubscriptionRoutingDisabled(ctx, sqlc.UpdateModelRouterInstallationSubscriptionRoutingDisabledParams{
		ID:                          parsed,
		ExternalID:                  externalID,
		SubscriptionRoutingDisabled: disabled,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateContentCaptureMode(ctx context.Context, externalID, id string, mode *string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationContentCaptureMode(ctx, sqlc.UpdateModelRouterInstallationContentCaptureModeParams{
		ID:                 parsed,
		ExternalID:         externalID,
		ContentCaptureMode: mode,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateHideTerminalSurfaces(ctx context.Context, externalID, id string, hide bool) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationHideTerminalSurfaces(ctx, sqlc.UpdateModelRouterInstallationHideTerminalSurfacesParams{
		ID:                   parsed,
		ExternalID:           externalID,
		HideTerminalSurfaces: hide,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateShowModelSelectionReasoning(ctx context.Context, externalID, id string, show bool) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	rows, err := dbbudget.Queries(r.tx).UpdateModelRouterInstallationShowModelSelectionReasoning(ctx, sqlc.UpdateModelRouterInstallationShowModelSelectionReasoningParams{
		ID: parsed, ExternalID: externalID, ShowModelSelectionReasoning: show,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

func (r *installationRepo) UpdateFlagOverrides(ctx context.Context, externalID, id string, overrides flags.Overrides) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(overrides)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.UpdateModelRouterInstallationFlagOverrides(ctx, sqlc.UpdateModelRouterInstallationFlagOverridesParams{
		ID:            parsed,
		ExternalID:    externalID,
		FlagOverrides: payload,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return auth.ErrInstallationNotFound
	}
	return nil
}

type apiKeyRepo struct {
	tx sqlc.DBTX
}

func (r *apiKeyRepo) Create(ctx context.Context, params auth.CreateAPIKeyParams) (*auth.APIKey, error) {
	installationID, err := uuid.Parse(params.InstallationID)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.CreateModelRouterAPIKey(ctx, sqlc.CreateModelRouterAPIKeyParams{
		InstallationID: installationID,
		ExternalID:     params.ExternalID,
		Name:           params.Name,
		KeyPrefix:      params.KeyPrefix,
		KeyHash:        params.KeyHash,
		KeySuffix:      params.KeySuffix,
		CreatedBy:      params.CreatedBy,
		Scope:          string(params.Scope),
		PublicJwk:      params.PublicJWK,
	})
	if err != nil {
		return nil, err
	}
	return toAuthAPIKey(row), nil
}

func (r *apiKeyRepo) GetActiveByHashWithInstallation(ctx context.Context, keyHash string) (*auth.APIKey, *auth.Installation, error) {
	q := dbbudget.Queries(r.tx)
	row, err := q.GetActiveModelRouterAPIKeyWithInstallationByHash(ctx, keyHash)
	if err != nil {
		return nil, nil, err
	}
	return toAuthAPIKey(row.RouterModelRouterAPIKey), toAuthInstallation(row.RouterModelRouterInstallation), nil
}

func (r *apiKeyRepo) ListForInstallation(ctx context.Context, installationID string) ([]*auth.APIKey, error) {
	parsed, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.ListModelRouterAPIKeysForInstallation(ctx, parsed)
	if err != nil {
		return nil, err
	}
	out := make([]*auth.APIKey, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAuthAPIKey(row))
	}
	return out, nil
}

func (r *apiKeyRepo) MarkUsed(ctx context.Context, id string) (bool, bool, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return false, false, err
	}
	queries := dbbudget.Queries(r.tx)
	updatedRows, err := queries.MarkModelRouterAPIKeyFirstUsed(ctx, parsed)
	if err != nil {
		return false, false, err
	}
	if updatedRows > 0 {
		return true, true, nil
	}
	refreshed, err := queries.RefreshModelRouterAPIKeyLastUsed(ctx, parsed)
	if err != nil {
		return false, false, err
	}
	return false, refreshed > 0, nil
}

func (r *apiKeyRepo) RefreshLastUsed(ctx context.Context, id string) (bool, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return false, err
	}
	rows, err := dbbudget.Queries(r.tx).RefreshModelRouterAPIKeyLastUsed(ctx, parsed)
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

func (r *apiKeyRepo) ClaimFirstRoutedPrompt(ctx context.Context, id string) (bool, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return false, err
	}
	updatedRows, err := dbbudget.Queries(r.tx).ClaimModelRouterAPIKeyFirstRoutedPrompt(ctx, parsed)
	if err != nil {
		return false, err
	}
	return updatedRows > 0, nil
}

func (r *apiKeyRepo) ReleaseFirstRoutedPrompt(ctx context.Context, id string) error {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	return dbbudget.Queries(r.tx).ReleaseModelRouterAPIKeyFirstRoutedPrompt(ctx, parsed)
}

func (r *apiKeyRepo) SoftDelete(ctx context.Context, installationID, id string) (int64, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return 0, err
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return 0, err
	}
	q := dbbudget.Queries(r.tx)
	return q.SoftDeleteModelRouterAPIKey(ctx, sqlc.SoftDeleteModelRouterAPIKeyParams{
		ID:             parsed,
		InstallationID: installationUUID,
	})
}
