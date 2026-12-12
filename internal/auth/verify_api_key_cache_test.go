package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"weave-os/router/internal/auth"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestService_VerifyAPIKey_SessionTokenNeverReachesBearerLookup(t *testing.T) {
	cache := newRecordingAPIKeyCache()
	svc, repo := makeServiceWithCacheAndCounter(t, cache)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), auth.SessionTokenPrefix+"_header.payload.signature")

	require.ErrorIs(t, err, auth.ErrInvalidToken)
	assert.Zero(t, repo.getCallCount(), "a session token verifies through VerifySessionToken, never as a hashed bearer")
	assert.Empty(t, cache.sets, "a session token must not leave a negative bearer entry behind")
}

func TestService_VerifyPlatformAPIKey_DoesNotCacheRecordWithoutUpstreamKeys(t *testing.T) {
	const rawToken = "rk_platform_token"
	hash, prefix, suffix := auth.APITokenFingerprint(rawToken)
	installation := &auth.Installation{ID: "inst-platform", ExternalID: "org-platform"}
	row := fakeKeyRow{
		apiKey:       &auth.APIKey{ID: "key-platform", InstallationID: installation.ID, KeyHash: hash, KeyPrefix: prefix, KeySuffix: suffix, Scope: auth.ScopeRouting},
		installation: installation,
	}
	cache := newRecordingAPIKeyCache()
	svc, _ := makeServiceWithCacheAndCounter(t, cache, row)

	_, key, _, err := svc.VerifyPlatformAPIKey(context.Background(), rawToken)

	require.NoError(t, err)
	assert.Equal(t, "key-platform", key.ID)
	assert.Empty(t, cache.sets, "a record loaded without BYOK keys would strip them from inference for the positive TTL")
}

func TestService_VerifyAPIKey_RejectsCachedAnalyticsRecord(t *testing.T) {
	const rawToken = "rk_cached_analytics_record"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	installation := &auth.Installation{ID: "inst-cached", ExternalID: "org-cached"}
	cache := newRecordingAPIKeyCache()
	cache.Set(keyHash, auth.CachedKey{
		APIKey:       &auth.APIKey{ID: "key-cached", InstallationID: installation.ID, KeyHash: keyHash, Scope: auth.ScopeAnalyticsRead},
		Installation: installation,
	})
	svc, repo := makeServiceWithCacheAndCounter(t, cache)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.ErrorIs(t, err, auth.ErrWrongKeyScope)
	assert.Zero(t, repo.getCallCount())
}

func TestService_VerifyAPIKey_WarmCacheHitIssuesNoUsageUpdates(t *testing.T) {
	const rawToken = "rk_warm_cache_usage_marks"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	installation := &auth.Installation{ID: "inst-warm", ExternalID: "org-warm"}
	key := &auth.APIKey{ID: "key-warm", InstallationID: installation.ID, KeyHash: keyHash, Scope: auth.ScopeRouting}
	apiKeys := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{keyHash: {apiKey: key, installation: installation}}}
	installations := &fakeInstallationRepository{}
	svc := auth.NewService(installations, apiKeys, nil, nil, newRecordingAPIKeyCache(), nil, frozenClock())

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return len(apiKeys.markUsedSnapshot()) == 1 && installations.firstRequestServedCount(installation.ID) == 1
	}, time.Second, time.Millisecond)

	for range 5 {
		_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
	}

	require.Never(t, func() bool {
		return len(apiKeys.markUsedSnapshot()) != 1 ||
			len(apiKeys.refreshedSnapshot()) != 0 ||
			installations.firstRequestServedCount(installation.ID) != 1
	}, 100*time.Millisecond, time.Millisecond,
		"a warm cache hit inside the coalescing window must not send a usage update")
}

func TestService_VerifyAPIKey_ConfirmedFirstUseSkipsFirstUseMarker(t *testing.T) {
	const rawToken = "rk_confirmed_first_use"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	usedAt := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	installation := &auth.Installation{ID: "inst-used", ExternalID: "org-used"}
	key := &auth.APIKey{
		ID: "key-used", InstallationID: installation.ID, KeyHash: keyHash,
		Scope: auth.ScopeRouting, LastUsedAt: &usedAt,
	}
	svc, apiKeys := makeService(t, fakeKeyRow{apiKey: key, installation: installation})

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return len(apiKeys.refreshedSnapshot()) == 1 }, time.Second, time.Millisecond)
	require.Empty(t, apiKeys.markUsedSnapshot(),
		"a key whose first use is already recorded must refresh last use without re-sending the first-use marker")
}

func TestService_VerifyAPIKey_RetriesUsageUpdateAfterDatabaseError(t *testing.T) {
	const rawToken = "rk_usage_update_retry"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	installation := &auth.Installation{ID: "inst-retry", ExternalID: "org-retry"}
	key := &auth.APIKey{ID: "key-retry", InstallationID: installation.ID, KeyHash: keyHash, Scope: auth.ScopeRouting}
	svc, apiKeys := makeService(t, fakeKeyRow{apiKey: key, installation: installation})
	apiKeys.markUsedErr = errors.New("database unavailable")

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(apiKeys.markUsedSnapshot()) == 1 }, time.Second, time.Millisecond)

	apiKeys.markUsedErr = nil
	require.Eventually(t, func() bool {
		_, _, _, _, verifyErr := svc.VerifyAPIKey(context.Background(), rawToken)
		return verifyErr == nil && len(apiKeys.markUsedSnapshot()) == 2
	}, time.Second, 5*time.Millisecond,
		"a usage update that failed on the database must be retried on a later request")
}
