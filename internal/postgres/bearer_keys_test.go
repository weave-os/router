package postgres_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/providers"
)

func TestReplaceBearerKeysPreservesLiveSettings(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	installationID := seedUserTestInstallation(t, pool).String()
	repo := postgres.NewExternalAPIKeyRepo(pool, auth.NoOpEncryptor{})
	svc := auth.NewService(nil, nil, repo, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	gateway := "https://gateway.example"
	key, err := svc.UpsertExternalAPIKey(ctx, installationID, auth.UpsertExternalAPIKeyParams{
		Provider:        providers.ProviderOpenAIGateway,
		BaseURL:         &gateway,
		RawKey:          "synthetic-original",
		FundingPriority: auth.FundingPriorityKeyFirst,
	})
	require.NoError(t, err)
	aliases := map[string]string{"gpt-5": "current"}
	_, err = repo.UpdateModelAliases(ctx, installationID, key.ID, aliases)
	require.NoError(t, err)

	original, err := repo.GetForInstallation(ctx, installationID)
	require.NoError(t, err)
	previousPrincipal := credentials.BuildCredentialsMap(original)[key.Provider].PrincipalID
	const keys = "synthetic-primary\nsynthetic-backup"
	_, err = svc.ReplaceBearerKeys(ctx, seedUserTestInstallation(t, pool).String(), key.ID, key.Provider, keys)
	require.ErrorIs(t, err, auth.ErrExternalAPIKeyNotFound)
	_, err = svc.ReplaceBearerKeys(ctx, installationID, key.ID, key.Provider, keys)
	require.NoError(t, err)
	stored, err := repo.GetForInstallation(ctx, installationID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.NotEqual(t, previousPrincipal, credentials.BuildCredentialsMap(stored)[key.Provider].PrincipalID)
	require.Equal(t, key.ID, stored[0].ID)
	require.Equal(t, aliases, stored[0].ModelAliases)
	require.Equal(t, auth.FundingPriorityKeyFirst, stored[0].FundingPriority)
	require.Equal(t, gateway, stored[0].BaseURL)
	require.Equal(t, keys, string(stored[0].Plaintext))
}
