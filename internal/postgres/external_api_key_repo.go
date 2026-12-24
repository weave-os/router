package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
)

type ExternalAPIKeyRepo struct {
	tx        sqlc.DBTX
	encryptor auth.Encryptor
}

func NewExternalAPIKeyRepo(tx sqlc.DBTX, encryptor auth.Encryptor) *ExternalAPIKeyRepo {
	return &ExternalAPIKeyRepo{tx: tx, encryptor: encryptor}
}

func (r *ExternalAPIKeyRepo) Create(ctx context.Context, params auth.CreateExternalAPIKeyParams) (*auth.ExternalAPIKey, error) {
	installationUUID, err := uuid.Parse(params.InstallationID)
	if err != nil {
		return nil, err
	}

	aliases, err := marshalModelAliases(params.ModelAliases)
	if err != nil {
		return nil, err
	}

	fundingPriority, err := auth.NormalizeFundingPriority(params.FundingPriority)
	if err != nil {
		return nil, err
	}

	federation, err := json.Marshal(params.FederationConfig)
	if err != nil {
		return nil, fmt.Errorf("encode federation configuration: %w", err)
	}
	if params.FederationConfig == nil {
		federation = nil
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.CreateExternalAPIKey(ctx, sqlc.CreateExternalAPIKeyParams{
		InstallationID: installationUUID,
		ExternalID:     params.ExternalID,
		Provider:       params.Provider,
		KeyCiphertext:  params.KeyCiphertext,
		KeyPrefix:      params.KeyPrefix,
		KeySuffix:      params.KeySuffix,
		KeyFingerprint: params.KeyFingerprint,
		Name:           params.Name,
		BaseURL:        params.BaseURL,
		ModelAliases:   aliases,

		IdentityHeaderName:     params.IdentityHeader,
		IdentityHeaderFormat:   params.IdentityHeaderFormat,
		ForwardedClientHeaders: params.ForwardedClientHeaders,
		BaggageHeader:          params.BaggageHeader,

		AuthType:         string(params.AuthType),
		FederationConfig: federation,
		AuthAccount:      params.AuthAccount,
		AuthUser:         params.AuthUser,
		FundingPriority:  string(fundingPriority),
		CreatedBy:        params.CreatedBy,
	})
	if err != nil {
		return nil, err
	}

	return toExternalAPIKey(row)
}

func (r *ExternalAPIKeyRepo) GetForInstallation(ctx context.Context, installationID string) ([]*auth.ExternalAPIKey, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}

	q := dbbudget.Queries(r.tx)
	rows, err := q.GetActiveExternalAPIKeysForInstallation(ctx, installationUUID)
	if err != nil {
		return nil, err
	}

	keys := make([]*auth.ExternalAPIKey, 0, len(rows))
	for _, row := range rows {
		key, err := toExternalAPIKey(row)
		if err != nil {
			return nil, err
		}
		if len(row.KeyCiphertext) > 0 {
			plaintext, err := auth.DecryptProviderSecret(r.encryptor, row.KeyCiphertext, row.ExternalID, row.Provider, key.AuthType)
			if err != nil {
				return nil, err
			}
			key.Plaintext = plaintext
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func (r *ExternalAPIKeyRepo) SoftDeleteByProvider(ctx context.Context, installationID, provider string) error {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	return q.SoftDeleteExternalAPIKeyByProvider(ctx, sqlc.SoftDeleteExternalAPIKeyByProviderParams{
		InstallationID: installationUUID,
		Provider:       provider,
	})
}

func (r *ExternalAPIKeyRepo) UpdateModelAliases(ctx context.Context, installationID, id string, aliases map[string]string) (*auth.ExternalAPIKey, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	keyUUID, err := uuid.Parse(id)
	if err != nil {
		return nil, err
	}
	encoded, err := marshalModelAliases(aliases)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.UpdateExternalAPIKeyModelAliases(ctx, sqlc.UpdateExternalAPIKeyModelAliasesParams{
		ID:             keyUUID,
		InstallationID: installationUUID,
		ModelAliases:   encoded,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, auth.ErrExternalAPIKeyNotFound
		}
		return nil, err
	}
	return toExternalAPIKey(row)
}

func (r *ExternalAPIKeyRepo) UpdateFundingPriority(ctx context.Context, installationID, id string, priority auth.FundingPriority) (*auth.ExternalAPIKey, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	keyUUID, err := uuid.Parse(id)
	if err != nil {
		return nil, err
	}
	row, err := dbbudget.Queries(r.tx).UpdateExternalAPIKeyFundingPriority(ctx, sqlc.UpdateExternalAPIKeyFundingPriorityParams{
		ID:              keyUUID,
		InstallationID:  installationUUID,
		FundingPriority: string(priority),
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, auth.ErrExternalAPIKeyNotFound
		}
		return nil, err
	}
	return toExternalAPIKey(row)
}

func (r *ExternalAPIKeyRepo) ActiveFundingPriority(ctx context.Context, installationID, provider string) (auth.FundingPriority, error) {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return "", err
	}
	priority, err := dbbudget.Queries(r.tx).GetActiveExternalAPIKeyFundingPriority(ctx, sqlc.GetActiveExternalAPIKeyFundingPriorityParams{
		InstallationID: installationUUID,
		Provider:       provider,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return auth.FundingPriority(priority), err
}

func (r *ExternalAPIKeyRepo) SoftDelete(ctx context.Context, installationID, id string) error {
	installationUUID, err := uuid.Parse(installationID)
	if err != nil {
		return err
	}
	keyUUID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	return q.SoftDeleteExternalAPIKey(ctx, sqlc.SoftDeleteExternalAPIKeyParams{
		ID:             keyUUID,
		InstallationID: installationUUID,
	})
}

func (r *ExternalAPIKeyRepo) MarkUsed(ctx context.Context, id string) error {
	keyUUID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	q := dbbudget.Queries(r.tx)
	return q.MarkExternalAPIKeyUsed(ctx, keyUUID)
}

func marshalModelAliases(aliases map[string]string) ([]byte, error) {
	if len(aliases) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(aliases)
	if err != nil {
		return nil, fmt.Errorf("encode model aliases: %w", err)
	}
	return encoded, nil
}

func toExternalAPIKey(row sqlc.RouterModelRouterExternalAPIKey) (*auth.ExternalAPIKey, error) {
	key := &auth.ExternalAPIKey{
		ID:             row.ID.String(),
		ExternalID:     row.ExternalID,
		InstallationID: row.InstallationID.String(),
		Provider:       row.Provider,
		KeyPrefix:      row.KeyPrefix,
		KeySuffix:      row.KeySuffix,
		KeyFingerprint: row.KeyFingerprint,
		BaseURL:        derefString(row.BaseURL),

		IdentityHeader:         derefString(row.IdentityHeaderName),
		IdentityHeaderFormat:   derefString(row.IdentityHeaderFormat),
		ForwardedClientHeaders: row.ForwardedClientHeaders,
		BaggageHeader:          derefString(row.BaggageHeader),

		AuthType:    auth.AuthType(row.AuthType),
		AuthAccount: derefString(row.AuthAccount),
		AuthUser:    derefString(row.AuthUser),
		CreatedAt:   timestampOrZero(row.CreatedAt),

		FundingPriority: auth.FundingPriority(row.FundingPriority),
	}
	key.Name = row.Name
	key.LastUsedAt = timestampPtr(row.LastUsedAt)
	if len(row.ModelAliases) > 0 {
		if err := json.Unmarshal(row.ModelAliases, &key.ModelAliases); err != nil {
			return nil, fmt.Errorf("decode model aliases for key %s: %w", key.ID, err)
		}
	}
	if len(row.FederationConfig) > 0 {
		if err := json.Unmarshal(row.FederationConfig, &key.FederationConfig); err != nil {
			return nil, fmt.Errorf("decode federation configuration for key %s: %w", key.ID, err)
		}
	}
	return key, nil
}

func (r *ExternalAPIKeyRepo) ReplaceBearerKeys(ctx context.Context, id string, params auth.CreateExternalAPIKeyParams) (*auth.ExternalAPIKey, error) {
	installationUUID, err := uuid.Parse(params.InstallationID)
	if err != nil {
		return nil, err
	}
	keyUUID, err := uuid.Parse(id)
	if err != nil {
		return nil, auth.ErrExternalAPIKeyNotFound
	}
	row, err := dbbudget.Queries(r.tx).UpdateExternalAPIKeyBearerSecrets(ctx, sqlc.UpdateExternalAPIKeyBearerSecretsParams{
		ID:             keyUUID,
		InstallationID: installationUUID,
		ExternalID:     params.ExternalID,
		Provider:       params.Provider,
		KeyCiphertext:  params.KeyCiphertext,
		KeyPrefix:      params.KeyPrefix,
		KeySuffix:      params.KeySuffix,
		KeyFingerprint: params.KeyFingerprint,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, auth.ErrExternalAPIKeyNotFound
	}
	if err != nil {
		return nil, err
	}
	return toExternalAPIKey(row)
}
