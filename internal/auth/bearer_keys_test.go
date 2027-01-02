package auth_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
)

func TestUpsertBearerPool(t *testing.T) {
	repo := &recordingExternalKeyRepo{}
	svc := makeServiceWithExternalKeys(t, repo)
	params := auth.UpsertExternalAPIKeyParams{Provider: providers.ProviderAnthropic, RawKey: "synthetic-primary\r\n synthetic-backup"}
	_, err := svc.UpsertExternalAPIKey(t.Context(), syntheticInstallation, params)
	require.NoError(t, err)
	require.Equal(t, "mary", repo.created.KeySuffix)
	require.Equal(t, "byok-pool-v1:synthetic-primary\nsynthetic-backup", string(repo.created.KeyCiphertext))
	for _, raw := range []string{"synthetic-primary\nsynthetic-primary", "synthetic-primary\n\nsynthetic-backup", "synthetic-primary\nsynthetic-backup\nsynthetic-third\nsynthetic-fourth", "synthetic-primary\nshort"} {
		params.RawKey = raw
		_, err = svc.UpsertExternalAPIKey(t.Context(), syntheticInstallation, params)
		require.ErrorIs(t, err, auth.ErrInvalidBearerKeys)
	}
}
