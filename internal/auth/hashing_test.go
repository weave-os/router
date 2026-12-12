package auth_test

import (
	"context"
	"strings"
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

func TestService_ListExternalAPIKeys_ReturnsOnlyDisplayPartsTheCurrentRuleAllows(t *testing.T) {
	sixteen := "sk-1234567890abc"
	seven := "sk-1234"
	forty := "sk-" + strings.Repeat("x", 33) + "wxyz"
	repo := &fakeExternalAPIKeyRepo{keys: []*auth.ExternalAPIKey{
		{ID: "ekid_sixteen", Provider: providers.ProviderAnthropic, AuthType: auth.AuthTypeBearer,
			KeyPrefix: sixteen[:8], KeySuffix: sixteen[len(sixteen)-4:], Plaintext: []byte(sixteen)},
		{ID: "ekid_seven", Provider: providers.ProviderOpenAI, AuthType: auth.AuthTypeBearer,
			KeyPrefix: seven, Plaintext: []byte(seven)},
		{ID: "ekid_forty", Provider: providers.ProviderOpenRouter, AuthType: auth.AuthTypeBearer,
			KeyPrefix: forty[:8], KeySuffix: forty[len(forty)-4:], Plaintext: []byte(forty)},
		{ID: "ekid_wif", Provider: providers.ProviderAnthropicGateway, AuthType: auth.AuthTypeWIF,
			Plaintext: []byte(forty)},
	}}
	svc := makeServiceWithExternalKeys(t, repo)

	keys, err := svc.ListExternalAPIKeys(context.Background(), syntheticInstallation)

	require.NoError(t, err)
	listed := map[string][2]string{}
	for _, key := range keys {
		listed[key.ID] = [2]string{key.KeyPrefix, key.KeySuffix}
	}
	assert.Equal(t, map[string][2]string{
		"ekid_sixteen": {"", ""},
		"ekid_seven":   {"", ""},
		"ekid_forty":   {"sk-xxxxx", "wxyz"},
		"ekid_wif":     {"", ""},
	}, listed, "the listing must return only display parts the current rule produces, and none for a key stored without them")
}

func legacySixteenCharacterKey() *auth.ExternalAPIKey {
	secret := "sk-1234567890abc"
	return &auth.ExternalAPIKey{
		ID: "ekid_sixteen", InstallationID: syntheticInstallation, Provider: providers.ProviderAnthropic, AuthType: auth.AuthTypeBearer,
		KeyPrefix: secret[:8], KeySuffix: secret[len(secret)-4:], Plaintext: []byte(secret),
	}
}

func TestService_SetExternalAPIKeyModelAliases_ReturnsNoDisplayPartsForLegacyShortKey(t *testing.T) {
	svc := makeServiceWithExternalKeys(t, &fakeExternalAPIKeyRepo{keys: []*auth.ExternalAPIKey{legacySixteenCharacterKey()}})

	key, err := svc.SetExternalAPIKeyModelAliases(context.Background(), syntheticInstallation, "ekid_sixteen", nil, nil)

	require.NoError(t, err)
	assert.Empty(t, key.KeyPrefix, "a 16-character key stored with 8 + 4 parts must not show them after an alias update")
	assert.Empty(t, key.KeySuffix)
}

func TestService_SetExternalAPIKeyFundingPriority_ReturnsNoDisplayPartsForLegacyShortKey(t *testing.T) {
	svc := makeServiceWithExternalKeys(t, &fakeExternalAPIKeyRepo{keys: []*auth.ExternalAPIKey{legacySixteenCharacterKey()}})

	key, err := svc.SetExternalAPIKeyFundingPriority(context.Background(), syntheticInstallation, "ekid_sixteen", auth.FundingPriorityKeyFirst)

	require.NoError(t, err)
	assert.Empty(t, key.KeyPrefix, "a 16-character key stored with 8 + 4 parts must not show them after a funding-priority update")
	assert.Empty(t, key.KeySuffix)
}
