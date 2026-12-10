package auth_test

import (
	"context"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPITokenFingerprint_TokenTooShortToMaskHasNoDisplayParts(t *testing.T) {
	for _, token := range []string{
		"sk-1234",
		"sk-123456789",
		"sk-1234567890abc",
		"sk-1234567890abcdefghij",
	} {
		t.Run(token, func(t *testing.T) {
			_, prefix, suffix := auth.APITokenFingerprint(token)
			assert.Empty(t, prefix, "a %d-character token must not expose a prefix", len(token))
			assert.Empty(t, suffix, "a %d-character token must not expose a suffix", len(token))
		})
	}
}

func TestAPITokenFingerprint_ShortestMaskableTokenKeepsOnlyEnds(t *testing.T) {
	_, prefix, suffix := auth.APITokenFingerprint("sk-1234567890abcdefghijk")
	assert.Equal(t, "sk-12345", prefix)
	assert.Equal(t, "hijk", suffix)
}

func TestAPITokenFingerprint_IssuedRoutingKeyKeepsBothEnds(t *testing.T) {
	token := auth.GenerateID(auth.APIKeyPrefix)
	_, prefix, suffix := auth.APITokenFingerprint(token)
	assert.Equal(t, token[:8], prefix)
	assert.Equal(t, token[len(token)-4:], suffix)
}

func TestService_UpsertExternalAPIKey_ShortSecretStoresNoDisplayParts(t *testing.T) {
	repo := &recordingExternalKeyRepo{}
	svc := makeServiceWithExternalKeys(t, repo)

	_, err := svc.UpsertExternalAPIKey(context.Background(), syntheticInstallation, auth.UpsertExternalAPIKeyParams{
		Provider: providers.ProviderAnthropic, RawKey: "sk-1234",
	})

	require.NoError(t, err)
	assert.Empty(t, repo.created.KeyPrefix, "a secret too short to mask must not be stored in the plaintext prefix column")
	assert.Empty(t, repo.created.KeySuffix)
	assert.Equal(t, "88dc28d0f030c55ed4ab77ed8faf098196cb1c05df778539800c9f1243fe6b4b", repo.created.KeyFingerprint,
		"the fingerprint still identifies the stored secret")
}
