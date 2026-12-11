package auth_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/observability"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeAPIKeyRepository struct {
	byHash   map[string]fakeKeyRow
	override error

	// echoCreate makes Create persist and echo back the params instead of
	// erroring, for tests that exercise issuance rather than verification.
	echoCreate bool

	// markUsedPanic, when true, causes MarkUsed to panic so fireMarkUsed recovery can be exercised.
	markUsedPanic bool
	markUsedErr   error

	mu       sync.Mutex
	markUsed []string
}

func (f *fakeAPIKeyRepository) markUsedSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.markUsed))
	copy(out, f.markUsed)
	return out
}

type fakeKeyRow struct {
	apiKey       *auth.APIKey
	installation *auth.Installation
}

func (f *fakeAPIKeyRepository) Create(ctx context.Context, params auth.CreateAPIKeyParams) (*auth.APIKey, error) {
	if !f.echoCreate {
		return nil, errors.New("not used by these tests")
	}
	return &auth.APIKey{
		ID:             params.ExternalID,
		InstallationID: params.InstallationID,
		ExternalID:     params.ExternalID,
		Name:           params.Name,
		KeyPrefix:      params.KeyPrefix,
		KeyHash:        params.KeyHash,
		KeySuffix:      params.KeySuffix,
		Scope:          params.Scope,
		CreatedBy:      params.CreatedBy,
	}, nil
}

func (f *fakeAPIKeyRepository) GetActiveByHashWithInstallation(ctx context.Context, keyHash string) (*auth.APIKey, *auth.Installation, error) {
	if f.override != nil {
		return nil, nil, f.override
	}
	row, ok := f.byHash[keyHash]
	if !ok {
		return nil, nil, sql.ErrNoRows
	}
	return row.apiKey, row.installation, nil
}

func (f *fakeAPIKeyRepository) ListForInstallation(ctx context.Context, installationID string) ([]*auth.APIKey, error) {
	return nil, errors.New("not used by these tests")
}

func (f *fakeAPIKeyRepository) MarkUsed(ctx context.Context, id string) (bool, error) {
	if f.markUsedPanic {
		panic("boom: mark used")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markUsedErr != nil {
		f.markUsed = append(f.markUsed, id)
		return false, f.markUsedErr
	}
	firstUse := true
	for _, seen := range f.markUsed {
		if seen == id {
			firstUse = false
			break
		}
	}
	f.markUsed = append(f.markUsed, id)
	return firstUse, nil
}

func (f *fakeAPIKeyRepository) SoftDelete(ctx context.Context, installationID, id string) (int64, error) {
	if f.override != nil {
		return 0, f.override
	}
	return 1, nil
}

type fakeExternalAPIKeyRepo struct {
	keys []*auth.ExternalAPIKey
	err  error
}

func (f *fakeExternalAPIKeyRepo) Create(ctx context.Context, params auth.CreateExternalAPIKeyParams) (*auth.ExternalAPIKey, error) {
	return nil, nil
}

func (f *fakeExternalAPIKeyRepo) GetForInstallation(ctx context.Context, installationID string) ([]*auth.ExternalAPIKey, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.keys, nil
}

func (f *fakeExternalAPIKeyRepo) SoftDeleteByProvider(ctx context.Context, installationID, provider string) error {
	return nil
}

func (f *fakeExternalAPIKeyRepo) SoftDelete(ctx context.Context, installationID, id string) error {
	return nil
}

func (f *fakeExternalAPIKeyRepo) UpdateModelAliases(ctx context.Context, installationID, id string, aliases map[string]string) (*auth.ExternalAPIKey, error) {
	for _, k := range f.keys {
		if k.ID == id {
			k.ModelAliases = aliases
			return k, nil
		}
	}
	return nil, f.err
}

func (f *fakeExternalAPIKeyRepo) MarkUsed(ctx context.Context, id string) error { return nil }

func (f *fakeExternalAPIKeyRepo) UpdateFundingPriority(ctx context.Context, installationID, id string, priority auth.FundingPriority) (*auth.ExternalAPIKey, error) {
	if f.err != nil {
		return nil, f.err
	}
	for _, k := range f.keys {
		if k.ID == id && k.InstallationID == installationID {
			k.FundingPriority = priority
			return k, nil
		}
	}
	return nil, auth.ErrExternalAPIKeyNotFound
}

func (f *fakeExternalAPIKeyRepo) ActiveFundingPriority(ctx context.Context, installationID, provider string) (auth.FundingPriority, error) {
	for _, k := range f.keys {
		if k.InstallationID == installationID && k.Provider == provider {
			return k.FundingPriority, nil
		}
	}
	return "", f.err
}

type fakeInstallationRepository struct {
	preferredProviderByID           map[string]string
	preferredProviderExternalByID   map[string]string
	excludedModelsByID              map[string][]string
	excludedModelsExternalByID      map[string]string
	allowedModelsByID               map[string][]string
	allowedModelsExternalByID       map[string]string
	excludedProvidersByID           map[string][]string
	excludedProvidersExternalByID   map[string]string
	routingQualityByID              map[string]*float64
	usageBypassEnabledByID          map[string]bool
	usageBypassThresholdByID        map[string]*float64
	subscriptionRoutingDisabledByID map[string]bool
	contentCaptureModeByID          map[string]*string
	hideTerminalSurfacesByID        map[string]bool
	showModelSelectionReasoningByID map[string]bool
	flagOverridesByID               map[string]flags.Overrides
	fastModeModelsByID              map[string][]string
	// firstRequestServedIDs counts MarkFirstRequestServed calls per installation.
	firstRequestServedIDs map[string]int
	mu                    sync.Mutex
	// updateErr, when set, is returned by Update* methods instead of recording —
	// simulates a zero-row update (stale/soft-deleted/cross-tenant id), which the
	// real postgres repo surfaces as auth.ErrInstallationNotFound.
	updateErr error
}

func (*fakeInstallationRepository) Create(ctx context.Context, params auth.CreateInstallationParams) (*auth.Installation, error) {
	return nil, errors.New("not used")
}
func (*fakeInstallationRepository) Get(ctx context.Context, externalID, id string) (*auth.Installation, error) {
	return nil, errors.New("not used")
}
func (*fakeInstallationRepository) ListForExternalID(ctx context.Context, externalID string) ([]*auth.Installation, error) {
	return nil, errors.New("not used")
}
func (*fakeInstallationRepository) SoftDelete(ctx context.Context, externalID, id string) error {
	return errors.New("not used")
}
func (f *fakeInstallationRepository) MarkFirstRequestServed(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.firstRequestServedIDs == nil {
		f.firstRequestServedIDs = map[string]int{}
	}
	f.firstRequestServedIDs[id]++
	return nil
}

// firstRequestServedCount reports how many times the installation was stamped.
func (f *fakeInstallationRepository) firstRequestServedCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.firstRequestServedIDs[id]
}
func (f *fakeInstallationRepository) UpdateExcludedModels(ctx context.Context, externalID, id string, models []string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.excludedModelsByID == nil {
		f.excludedModelsByID = map[string][]string{}
	}
	if f.excludedModelsExternalByID == nil {
		f.excludedModelsExternalByID = map[string]string{}
	}
	f.excludedModelsByID[id] = append([]string{}, models...)
	f.excludedModelsExternalByID[id] = externalID
	return nil
}
func (f *fakeInstallationRepository) UpdateRouteRequestsPerMinute(context.Context, string, *int) error {
	return nil
}

func (f *fakeInstallationRepository) UpdateRouteDecisionModelAliases(context.Context, string, string, map[string]string) error {
	return f.updateErr
}

func (f *fakeInstallationRepository) UpdateFastModeModels(ctx context.Context, externalID, id string, models []string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.fastModeModelsByID == nil {
		f.fastModeModelsByID = map[string][]string{}
	}
	f.fastModeModelsByID[id] = append([]string{}, models...)
	return nil
}
func (f *fakeInstallationRepository) UpdateAllowedModels(ctx context.Context, externalID, id string, models []string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.allowedModelsByID == nil {
		f.allowedModelsByID = map[string][]string{}
	}
	if f.allowedModelsExternalByID == nil {
		f.allowedModelsExternalByID = map[string]string{}
	}
	f.allowedModelsByID[id] = append([]string{}, models...)
	f.allowedModelsExternalByID[id] = externalID
	return nil
}
func (f *fakeInstallationRepository) UpdateExcludedProviders(ctx context.Context, externalID, id string, providerNames []string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.excludedProvidersByID == nil {
		f.excludedProvidersByID = map[string][]string{}
	}
	if f.excludedProvidersExternalByID == nil {
		f.excludedProvidersExternalByID = map[string]string{}
	}
	f.excludedProvidersByID[id] = append([]string{}, providerNames...)
	f.excludedProvidersExternalByID[id] = externalID
	return nil
}
func (f *fakeInstallationRepository) UpdatePreferredProvider(ctx context.Context, externalID, id string, provider string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.preferredProviderByID == nil {
		f.preferredProviderByID = map[string]string{}
	}
	if f.preferredProviderExternalByID == nil {
		f.preferredProviderExternalByID = map[string]string{}
	}
	f.preferredProviderByID[id] = provider
	f.preferredProviderExternalByID[id] = externalID
	return nil
}
func (f *fakeInstallationRepository) UpdateRoutingPreference(ctx context.Context, externalID, id string, qualityWeight *float64) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.routingQualityByID == nil {
		f.routingQualityByID = map[string]*float64{}
	}
	f.routingQualityByID[id] = qualityWeight
	return nil
}
func (f *fakeInstallationRepository) UpdateContentCaptureMode(ctx context.Context, externalID, id string, mode *string) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.contentCaptureModeByID == nil {
		f.contentCaptureModeByID = map[string]*string{}
	}
	f.contentCaptureModeByID[id] = mode
	return nil
}
func (f *fakeInstallationRepository) UpdateSubscriptionRoutingDisabled(ctx context.Context, externalID, id string, disabled bool) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.subscriptionRoutingDisabledByID == nil {
		f.subscriptionRoutingDisabledByID = map[string]bool{}
	}
	f.subscriptionRoutingDisabledByID[id] = disabled
	return nil
}
func (f *fakeInstallationRepository) UpdateFlagOverrides(ctx context.Context, externalID, id string, overrides flags.Overrides) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.flagOverridesByID == nil {
		f.flagOverridesByID = map[string]flags.Overrides{}
	}
	f.flagOverridesByID[id] = overrides
	return nil
}
func (f *fakeInstallationRepository) UpdateHideTerminalSurfaces(ctx context.Context, externalID, id string, hide bool) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.hideTerminalSurfacesByID == nil {
		f.hideTerminalSurfacesByID = map[string]bool{}
	}
	f.hideTerminalSurfacesByID[id] = hide
	return nil
}
func (f *fakeInstallationRepository) UpdateShowModelSelectionReasoning(ctx context.Context, externalID, id string, show bool) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.showModelSelectionReasoningByID == nil {
		f.showModelSelectionReasoningByID = map[string]bool{}
	}
	f.showModelSelectionReasoningByID[id] = show
	return nil
}
func (f *fakeInstallationRepository) UpdateUsageBypass(ctx context.Context, externalID, id string, enabled bool, threshold *float64) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	if f.usageBypassEnabledByID == nil {
		f.usageBypassEnabledByID = map[string]bool{}
	}
	if f.usageBypassThresholdByID == nil {
		f.usageBypassThresholdByID = map[string]*float64{}
	}
	f.usageBypassEnabledByID[id] = enabled
	f.usageBypassThresholdByID[id] = threshold
	return nil
}

func frozenClock() auth.Clock {
	t := time.Date(2026, 4, 27, 12, 0, 0, 0, time.UTC)
	return func() time.Time { return t }
}

func makeService(t *testing.T, rows ...fakeKeyRow) (*auth.Service, *fakeAPIKeyRepository) {
	t.Helper()
	svc, apiKeys, _ := makeServiceWithInstallations(t, rows...)
	return svc, apiKeys
}

// makeServiceWithInstallations is makeService plus a handle on the installation
// repo, for tests that assert on the installation-level onboarding stamp.
func makeServiceWithInstallations(
	t *testing.T,
	rows ...fakeKeyRow,
) (*auth.Service, *fakeAPIKeyRepository, *fakeInstallationRepository) {
	t.Helper()
	apiKeys := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}
	for _, row := range rows {
		apiKeys.byHash[row.apiKey.KeyHash] = row
	}
	installations := &fakeInstallationRepository{}
	svc := auth.NewService(
		installations,
		apiKeys,
		nil,
		nil,
		auth.NoOpAPIKeyCache{},
		nil,
		frozenClock(),
	)
	return svc, apiKeys, installations
}

type recordingAPIKeyCache struct {
	mu            sync.Mutex
	store         map[string]auth.CachedKey
	byInst        map[string]map[string]struct{}
	hits          int
	sets          []recordedSet
	invalidations []string
}

type recordedSet struct {
	keyHash string
	entry   auth.CachedKey
}

func newRecordingAPIKeyCache() *recordingAPIKeyCache {
	return &recordingAPIKeyCache{
		store:  map[string]auth.CachedKey{},
		byInst: map[string]map[string]struct{}{},
	}
}

func (c *recordingAPIKeyCache) Get(keyHash string) (auth.CachedKey, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.store[keyHash]
	if ok {
		c.hits++
	}
	return v, ok
}

func (c *recordingAPIKeyCache) Set(keyHash string, entry auth.CachedKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store[keyHash] = entry
	c.sets = append(c.sets, recordedSet{keyHash: keyHash, entry: entry})
	if !entry.Negative && entry.Installation != nil && entry.Installation.ID != "" {
		hashes, ok := c.byInst[entry.Installation.ID]
		if !ok {
			hashes = map[string]struct{}{}
			c.byInst[entry.Installation.ID] = hashes
		}
		hashes[keyHash] = struct{}{}
	}
}

func (c *recordingAPIKeyCache) InvalidateInstallation(installationID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidations = append(c.invalidations, installationID)
	hashes := c.byInst[installationID]
	delete(c.byInst, installationID)
	for hash := range hashes {
		entry, ok := c.store[hash]
		if !ok || entry.Negative {
			continue
		}
		delete(c.store, hash)
	}
}

func (c *recordingAPIKeyCache) invalidationSnapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.invalidations))
	copy(out, c.invalidations)
	return out
}

func (c *recordingAPIKeyCache) hitCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits
}

func (c *recordingAPIKeyCache) setSnapshot() []recordedSet {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]recordedSet, len(c.sets))
	copy(out, c.sets)
	return out
}

type repoCallCounter struct {
	*fakeAPIKeyRepository
	mu       sync.Mutex
	getCalls int
}

func (r *repoCallCounter) GetActiveByHashWithInstallation(ctx context.Context, keyHash string) (*auth.APIKey, *auth.Installation, error) {
	r.mu.Lock()
	r.getCalls++
	r.mu.Unlock()
	return r.fakeAPIKeyRepository.GetActiveByHashWithInstallation(ctx, keyHash)
}

func (r *repoCallCounter) getCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getCalls
}

func TestService_VerifyAPIKey_RejectsTokenWithWrongPrefix(t *testing.T) {
	svc, apiKeys := makeService(t)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), "wcckey_irrelevant")

	require.ErrorIs(t, err, auth.ErrInvalidPrefix,
		"non-rk_ tokens must be rejected with ErrInvalidPrefix")
	assert.Empty(t, apiKeys.markUsedSnapshot(),
		"VerifyAPIKey must not touch the api_keys repo when the prefix is wrong")
}

func TestService_VerifyAPIKey_RejectsEmptyToken(t *testing.T) {
	svc, _ := makeService(t)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), "")

	require.ErrorIs(t, err, auth.ErrInvalidPrefix,
		"empty tokens must be rejected with ErrInvalidPrefix (no prefix)")
}

func TestService_VerifyAPIKey_RejectsUnknownToken(t *testing.T) {
	svc, _ := makeService(t)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), "rk_unknown")

	require.ErrorIs(t, err, auth.ErrInvalidToken,
		"a rk_ token whose hash isn't in the repo must return ErrInvalidToken")
}

func TestService_VerifyAPIKey_RejectionReasons(t *testing.T) {
	cache := newRecordingAPIKeyCache()
	svc, repo := makeServiceWithCacheAndCounter(t, cache)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), "rk_unknown")
	assert.Equal(t, auth.RejectionUnknownAPIKey, auth.RejectionReasonOf(err))
	_, _, _, _, err = svc.VerifyAPIKey(context.Background(), "rk_unknown")
	assert.Equal(t, auth.RejectionUnknownAPIKey, auth.RejectionReasonOf(err), "a negative cache hit keeps the reason")
	assert.Equal(t, 1, repo.getCalls, "the second lookup is served from the negative cache")
	assert.Equal(t, 1, cache.hits)
	_, _, _, _, err = svc.VerifyAPIKey(context.Background(), "not-a-router-key")
	assert.Equal(t, auth.RejectionInvalidPrefix, auth.RejectionReasonOf(err))
}

func TestService_VerifyAPIKey_PropagatesNonNotFoundRepoError(t *testing.T) {
	svc, apiKeys := makeService(t)
	repoErr := errors.New("postgres connection refused")
	apiKeys.override = repoErr

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), "rk_anything")

	require.Error(t, err)
	require.NotErrorIs(t, err, auth.ErrInvalidToken,
		"infrastructure failures must surface as their own errors, not as ErrInvalidToken")
	require.NotErrorIs(t, err, auth.ErrInvalidPrefix)
	assert.Contains(t, err.Error(), "postgres connection refused",
		"original repo error must propagate so on-call can identify infrastructure failures")
}

func TestService_VerifyAPIKey_HappyPathReturnsInstallationAndKey(t *testing.T) {
	rawToken := "rk_demo_token_for_test_only"
	keyHash := auth.HashAPIKeySHA256(rawToken)

	wantInstall := &auth.Installation{
		ID:         "install_abc",
		ExternalID: "org_acme",
		Name:       "production-api",
		CreatedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		UpdatedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	wantKey := &auth.APIKey{
		ID:             "key_xyz",
		InstallationID: wantInstall.ID,
		ExternalID:     wantInstall.ExternalID,
		KeyPrefix:      "rk_",
		KeyHash:        keyHash,
		KeySuffix:      "only",
		CreatedAt:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	svc, apiKeys := makeService(t, fakeKeyRow{apiKey: wantKey, installation: wantInstall})

	gotInstall, gotKey, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err)
	require.NotNil(t, gotInstall)
	require.NotNil(t, gotKey)

	assert.Equal(t, "production-api", gotInstall.Name)
	assert.Equal(t, "org_acme", gotInstall.ExternalID)
	assert.Equal(t, "key_xyz", gotKey.ID)
	assert.Equal(t, keyHash, gotKey.KeyHash)

	require.Eventually(t, func() bool {
		snap := apiKeys.markUsedSnapshot()
		return len(snap) == 1 && snap[0] == "key_xyz"
	}, 500*time.Millisecond, 10*time.Millisecond,
		"VerifyAPIKey must asynchronously call MarkUsed with the matched key id")
}

// VerifyAPIKey must stamp the installation-level onboarding flag, not just
// the key's last_used_at, so the flag survives key rotation.
func TestService_VerifyAPIKey_StampsInstallationFirstRequestServed(t *testing.T) {
	rawToken := "rk_first_request_token_for_test"
	keyHash := auth.HashAPIKeySHA256(rawToken)

	install := &auth.Installation{ID: "install_onboard", ExternalID: "org_acme", Name: "prod"}
	key := &auth.APIKey{
		ID:             "key_onboard",
		InstallationID: install.ID,
		KeyHash:        keyHash,
		Scope:          auth.ScopeRouting,
	}

	svc, _, installations := makeServiceWithInstallations(t, fakeKeyRow{apiKey: key, installation: install})

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return installations.firstRequestServedCount("install_onboard") == 1
	}, 500*time.Millisecond, 10*time.Millisecond,
		"a routed request must stamp the installation's first_request_served_at")
}

// An analytics read is not a routed request and must not advance onboarding.
func TestService_VerifyAnalyticsKey_DoesNotStampFirstRequestServed(t *testing.T) {
	rawToken := "ra_analytics_token_for_test"
	keyHash := auth.HashAPIKeySHA256(rawToken)

	install := &auth.Installation{ID: "install_analytics", ExternalID: "org_acme", Name: "prod"}
	key := &auth.APIKey{
		ID:             "key_analytics",
		InstallationID: install.ID,
		KeyHash:        keyHash,
		Scope:          auth.ScopeAnalyticsRead,
	}

	svc, apiKeys, installations := makeServiceWithInstallations(t, fakeKeyRow{apiKey: key, installation: install})

	_, _, err := svc.VerifyAnalyticsAPIKey(context.Background(), rawToken)
	require.NoError(t, err)

	// Wait for the async MarkUsed to land, so the assertion below observes the
	// completed goroutine rather than racing ahead of it.
	require.Eventually(t, func() bool {
		return len(apiKeys.markUsedSnapshot()) == 1
	}, 500*time.Millisecond, 10*time.Millisecond)

	assert.Zero(t, installations.firstRequestServedCount("install_analytics"),
		"reading the analytics export must not mark the installation as having served a request")
}

type synchronizedLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *synchronizedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func TestService_VerifyAPIKey_RecoversFromMarkUsedPanic(t *testing.T) {
	rawToken := "rk_panic_token_for_test_only"
	keyHash := auth.HashAPIKeySHA256(rawToken)

	wantInstall := &auth.Installation{
		ID:         "install_panic",
		ExternalID: "org_panic",
		Name:       "panic-api",
		CreatedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		UpdatedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	wantKey := &auth.APIKey{
		ID:             "key_panic",
		InstallationID: wantInstall.ID,
		ExternalID:     wantInstall.ExternalID,
		KeyPrefix:      "rk_",
		KeyHash:        keyHash,
		KeySuffix:      "only",
		CreatedAt:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	svc, apiKeys := makeService(t, fakeKeyRow{apiKey: wantKey, installation: wantInstall})
	apiKeys.markUsedPanic = true

	// Prime observability's sync.Once before overriding slog.Default; otherwise the goroutine's
	// first Get() call races SetDefault and resets the handler.
	observability.Get()

	var buf synchronizedLogBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	require.NotPanics(t, func() {
		gotInstall, gotKey, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
		require.NotNil(t, gotInstall)
		require.NotNil(t, gotKey)
	}, "a panicking MarkUsed must not crash the request path")

	require.Eventually(t, func() bool {
		return strings.Contains(buf.String(), "Background goroutine panicked") &&
			strings.Contains(buf.String(), "fireMarkUsed")
	}, 500*time.Millisecond, 10*time.Millisecond,
		"the async fireMarkUsed goroutine must recover and log the panic")
}

func makeServiceWithCacheAndCounter(t *testing.T, cache auth.APIKeyCache, rows ...fakeKeyRow) (*auth.Service, *repoCallCounter) {
	t.Helper()
	bare := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}
	for _, row := range rows {
		bare.byHash[row.apiKey.KeyHash] = row
	}
	counter := &repoCallCounter{fakeAPIKeyRepository: bare}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		counter,
		nil,
		nil,
		cache,
		nil,
		frozenClock(),
	)
	return svc, counter
}

func TestService_VerifyAPIKey_CacheHitSkipsRepo(t *testing.T) {
	rawToken := "rk_cache_hit_test"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{
		ID:         "install_cached",
		ExternalID: "org_cached",
		Name:       "cached-tenant",
	}
	wantKey := &auth.APIKey{
		ID:             "key_cached",
		InstallationID: wantInstall.ID,
		ExternalID:     wantInstall.ExternalID,
		KeyHash:        keyHash,
	}

	cache := newRecordingAPIKeyCache()
	cache.Set(keyHash, auth.CachedKey{APIKey: wantKey, Installation: wantInstall})

	svc, repo := makeServiceWithCacheAndCounter(t, cache, fakeKeyRow{apiKey: wantKey, installation: wantInstall})

	gotInstall, gotKey, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err)
	assert.Equal(t, "install_cached", gotInstall.ID,
		"a cache hit must return the cached installation, not a freshly-fetched one")
	assert.Equal(t, "key_cached", gotKey.ID,
		"a cache hit must return the cached api key")
	assert.Equal(t, 0, repo.getCallCount(),
		"a cache hit must short-circuit the DB lookup; GetActiveByHashWithInstallation must NOT be called")
	assert.Equal(t, 1, cache.hitCount(),
		"VerifyAPIKey must consult the cache exactly once per call")
}

func TestService_VerifyAPIKey_NegativeCacheHitSkipsRepo(t *testing.T) {
	rawToken := "rk_known_bad_token"
	keyHash := auth.HashAPIKeySHA256(rawToken)

	cache := newRecordingAPIKeyCache()
	cache.Set(keyHash, auth.CachedKey{Negative: true})

	svc, repo := makeServiceWithCacheAndCounter(t, cache)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.ErrorIs(t, err, auth.ErrInvalidToken,
		"a negative cache hit must return ErrInvalidToken without consulting the DB")
	assert.Equal(t, 0, repo.getCallCount(),
		"a negative cache hit must short-circuit the DB lookup")
}

func TestService_VerifyAPIKey_PopulatesCacheOnSuccessfulMiss(t *testing.T) {
	rawToken := "rk_to_be_cached"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{ID: "install_new", ExternalID: "org_new", Name: "fresh"}
	wantKey := &auth.APIKey{ID: "key_new", InstallationID: wantInstall.ID, ExternalID: wantInstall.ExternalID, KeyHash: keyHash}

	cache := newRecordingAPIKeyCache()
	svc, repo := makeServiceWithCacheAndCounter(t, cache, fakeKeyRow{apiKey: wantKey, installation: wantInstall})

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err)
	assert.Equal(t, 1, repo.getCallCount(),
		"a cache miss must consult the DB exactly once")

	sets := cache.setSnapshot()
	require.Len(t, sets, 1, "VerifyAPIKey must populate the cache after a successful DB lookup")
	assert.Equal(t, keyHash, sets[0].keyHash,
		"the cache key must be the SHA-256 hash of the bearer token")
	assert.False(t, sets[0].entry.Negative, "a successful lookup must populate a positive cache entry")
	require.NotNil(t, sets[0].entry.APIKey)
	assert.Equal(t, "key_new", sets[0].entry.APIKey.ID)
	require.NotNil(t, sets[0].entry.Installation)
	assert.Equal(t, "install_new", sets[0].entry.Installation.ID)
}

func TestService_VerifyAPIKey_PopulatesNegativeCacheOnNotFound(t *testing.T) {
	rawToken := "rk_definitely_not_in_db"
	keyHash := auth.HashAPIKeySHA256(rawToken)

	cache := newRecordingAPIKeyCache()
	svc, repo := makeServiceWithCacheAndCounter(t, cache)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.ErrorIs(t, err, auth.ErrInvalidToken)
	assert.Equal(t, 1, repo.getCallCount())

	sets := cache.setSnapshot()
	require.Len(t, sets, 1, "VerifyAPIKey must negative-cache an unknown token to defend the DB from credential stuffing")
	assert.Equal(t, keyHash, sets[0].keyHash)
	assert.True(t, sets[0].entry.Negative,
		"the cache entry for an unknown token must be marked Negative=true")
}

func TestService_VerifyAPIKey_DoesNotCacheTransportErrors(t *testing.T) {
	rawToken := "rk_db_will_error"
	cache := newRecordingAPIKeyCache()
	svc, repo := makeServiceWithCacheAndCounter(t, cache)
	repo.override = errors.New("postgres connection refused")

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.Error(t, err)
	require.NotErrorIs(t, err, auth.ErrInvalidToken,
		"a transport error must not collapse into ErrInvalidToken")
	assert.Empty(t, cache.setSnapshot(),
		"transport errors must NOT populate the cache; the next request might succeed")
}

func makeServiceWithExternalKeys(t *testing.T, externalRepo auth.ExternalAPIKeyRepository, rows ...fakeKeyRow) *auth.Service {
	t.Helper()
	apiKeys := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}
	for _, row := range rows {
		apiKeys.byHash[row.apiKey.KeyHash] = row
	}
	return auth.NewService(
		&fakeInstallationRepository{},
		apiKeys,
		externalRepo,
		nil,
		auth.NoOpAPIKeyCache{},
		nil,
		frozenClock(),
	)
}

func TestService_VerifyAPIKey_WithExternalKeys(t *testing.T) {
	rawToken := "rk_byok_test_token"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{
		ID:         "install_byok",
		ExternalID: "org_byok",
		Name:       "byok-tenant",
	}
	wantKey := &auth.APIKey{
		ID:             "key_byok",
		InstallationID: wantInstall.ID,
		ExternalID:     wantInstall.ExternalID,
		KeyHash:        keyHash,
	}
	externalKey := &auth.ExternalAPIKey{
		ID:             "ext-key-1",
		InstallationID: wantInstall.ID,
		Provider:       "anthropic",
		Plaintext:      []byte("sk-ant-test-key"),
	}
	fakeExternal := &fakeExternalAPIKeyRepo{keys: []*auth.ExternalAPIKey{externalKey}}
	svc := makeServiceWithExternalKeys(t, fakeExternal, fakeKeyRow{apiKey: wantKey, installation: wantInstall})

	_, _, externalKeys, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err)
	require.Len(t, externalKeys, 1,
		"VerifyAPIKey must return external keys fetched for the installation")
	assert.Equal(t, "anthropic", externalKeys[0].Provider)
	assert.Equal(t, []byte("sk-ant-test-key"), externalKeys[0].Plaintext)
}

func TestService_VerifyAPIKey_ExternalKeyErrorIsNonFatal(t *testing.T) {
	rawToken := "rk_extkey_error_test"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{
		ID:         "install_extfail",
		ExternalID: "org_extfail",
		Name:       "extfail-tenant",
	}
	wantKey := &auth.APIKey{
		ID:             "key_extfail",
		InstallationID: wantInstall.ID,
		ExternalID:     wantInstall.ExternalID,
		KeyHash:        keyHash,
	}
	fakeExternal := &fakeExternalAPIKeyRepo{err: errors.New("external key repo unavailable")}
	svc := makeServiceWithExternalKeys(t, fakeExternal, fakeKeyRow{apiKey: wantKey, installation: wantInstall})

	gotInstall, gotKey, externalKeys, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err,
		"an external key fetch error must not fail authentication")
	require.NotNil(t, gotInstall)
	require.NotNil(t, gotKey)
	assert.Nil(t, externalKeys,
		"when external key fetch fails, externalKeys must be nil rather than an error")
}

func TestService_VerifyAPIKey_ExternalKeysAreCached(t *testing.T) {
	rawToken := "rk_extkey_cache_test"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{
		ID:         "install_extcache",
		ExternalID: "org_extcache",
		Name:       "extcache-tenant",
	}
	wantKey := &auth.APIKey{
		ID:             "key_extcache",
		InstallationID: wantInstall.ID,
		ExternalID:     wantInstall.ExternalID,
		KeyHash:        keyHash,
	}
	externalKey := &auth.ExternalAPIKey{
		ID:             "ext-cached-1",
		InstallationID: wantInstall.ID,
		Provider:       "openai",
		Plaintext:      []byte("sk-openai-test"),
	}
	fakeExternal := &fakeExternalAPIKeyRepo{keys: []*auth.ExternalAPIKey{externalKey}}

	cache := newRecordingAPIKeyCache()
	bare := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{
		keyHash: {apiKey: wantKey, installation: wantInstall},
	}}
	counter := &repoCallCounter{fakeAPIKeyRepository: bare}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		counter,
		fakeExternal,
		nil,
		cache,
		nil,
		frozenClock(),
	)

	// First call: populates cache with external keys.
	_, _, externalKeys1, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Len(t, externalKeys1, 1)

	// Second call: should hit the cache — DB must not be called again.
	_, _, externalKeys2, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Len(t, externalKeys2, 1,
		"external keys must be returned on a cache hit")
	assert.Equal(t, 1, counter.getCallCount(),
		"the repo must only be called once; the second call must be served from cache")
}

func TestService_SetInstallationFastModeModels(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())

	fastCapable := map[string]struct{}{"gpt-5.6-luna": {}, "claude-opus-4-7": {}}

	t.Run("persists deduped list", func(t *testing.T) {
		out, err := svc.SetInstallationFastModeModels(context.Background(), "ext-1", "inst-1", []string{"gpt-5.6-luna", "gpt-5.6-luna", "claude-opus-4-7"}, fastCapable)
		require.NoError(t, err)
		assert.Equal(t, []string{"gpt-5.6-luna", "claude-opus-4-7"}, out)
		assert.Equal(t, []string{"gpt-5.6-luna", "claude-opus-4-7"}, installRepo.fastModeModelsByID["inst-1"])
	})

	t.Run("rejects model without a fast tier", func(t *testing.T) {
		_, err := svc.SetInstallationFastModeModels(context.Background(), "ext-1", "inst-1", []string{"claude-sonnet-4-6"}, fastCapable)
		require.ErrorIs(t, err, auth.ErrModelNotFastCapable)
	})

	t.Run("nil models persists empty slice", func(t *testing.T) {
		out, err := svc.SetInstallationFastModeModels(context.Background(), "ext-3", "inst-3", nil, fastCapable)
		require.NoError(t, err)
		assert.Equal(t, []string{}, out)
		assert.Equal(t, []string{}, installRepo.fastModeModelsByID["inst-3"])
	})

	t.Run("zero-row update surfaces repo error", func(t *testing.T) {
		failing := &fakeInstallationRepository{updateErr: auth.ErrInstallationNotFound}
		failingSvc := auth.NewService(failing, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())
		_, err := failingSvc.SetInstallationFastModeModels(context.Background(), "ext-1", "inst-1", []string{"gpt-5.6-luna"}, fastCapable)
		require.ErrorIs(t, err, auth.ErrInstallationNotFound)
	})
}

func TestService_SetInstallationExcludedModels(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())

	allowed := map[string]struct{}{"gpt-4o": {}, "claude-opus-4-7": {}}

	t.Run("persists deduped list scoped by external_id", func(t *testing.T) {
		out, err := svc.SetInstallationExcludedModels(context.Background(), "ext-1", "inst-1", []string{"gpt-4o", "gpt-4o", "claude-opus-4-7"}, allowed)
		require.NoError(t, err)
		assert.Equal(t, []string{"gpt-4o", "claude-opus-4-7"}, out, "duplicates collapsed; order preserved")
		assert.Equal(t, []string{"gpt-4o", "claude-opus-4-7"}, installRepo.excludedModelsByID["inst-1"])
		assert.Equal(t, "ext-1", installRepo.excludedModelsExternalByID["inst-1"],
			"external_id must be propagated to the repo for cross-tenant scoping")
	})

	t.Run("rejects unknown model with ErrUnknownModel", func(t *testing.T) {
		_, err := svc.SetInstallationExcludedModels(context.Background(), "ext-1", "inst-1", []string{"gemini-nope"}, allowed)
		require.Error(t, err)
		assert.ErrorIs(t, err, auth.ErrUnknownModel)
	})

	t.Run("nil allowed skips validation", func(t *testing.T) {
		out, err := svc.SetInstallationExcludedModels(context.Background(), "ext-2", "inst-2", []string{"anything-goes"}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"anything-goes"}, out)
	})

	t.Run("nil models persists empty slice", func(t *testing.T) {
		out, err := svc.SetInstallationExcludedModels(context.Background(), "ext-3", "inst-3", nil, allowed)
		require.NoError(t, err)
		assert.Equal(t, []string{}, out)
		assert.Equal(t, []string{}, installRepo.excludedModelsByID["inst-3"])
	})
}

func TestService_SetInstallationExcludedProviders(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())

	allowed := map[string]struct{}{"anthropic": {}, "fireworks": {}}

	t.Run("persists deduped list scoped by external_id", func(t *testing.T) {
		out, err := svc.SetInstallationExcludedProviders(context.Background(), "ext-1", "inst-1", []string{"fireworks", "fireworks", "anthropic"}, allowed)
		require.NoError(t, err)
		assert.Equal(t, []string{"fireworks", "anthropic"}, out, "duplicates collapsed; order preserved")
		assert.Equal(t, []string{"fireworks", "anthropic"}, installRepo.excludedProvidersByID["inst-1"])
		assert.Equal(t, "ext-1", installRepo.excludedProvidersExternalByID["inst-1"],
			"external_id must be propagated to the repo for cross-tenant scoping")
	})

	t.Run("rejects unknown provider with ErrUnknownProvider", func(t *testing.T) {
		_, err := svc.SetInstallationExcludedProviders(context.Background(), "ext-1", "inst-1", []string{"acme-cloud"}, allowed)
		require.Error(t, err)
		assert.ErrorIs(t, err, auth.ErrUnknownProvider)
	})

	t.Run("nil allowed skips validation", func(t *testing.T) {
		out, err := svc.SetInstallationExcludedProviders(context.Background(), "ext-2", "inst-2", []string{"anything-goes"}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"anything-goes"}, out)
	})

	t.Run("nil providers persists empty slice", func(t *testing.T) {
		out, err := svc.SetInstallationExcludedProviders(context.Background(), "ext-3", "inst-3", nil, allowed)
		require.NoError(t, err)
		assert.Equal(t, []string{}, out)
		assert.Equal(t, []string{}, installRepo.excludedProvidersByID["inst-3"])
	})
}

func TestService_SetInstallationRoutingPreference(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())

	t.Run("persists quality weight scoped by external_id", func(t *testing.T) {
		quality := 0.6
		err := svc.SetInstallationRoutingPreference(context.Background(), "ext-1", "inst-1", &quality)
		require.NoError(t, err)
		require.NotNil(t, installRepo.routingQualityByID["inst-1"])
		assert.InDelta(t, 0.6, *installRepo.routingQualityByID["inst-1"], 1e-9)
	})

	t.Run("nil clears the preference", func(t *testing.T) {
		err := svc.SetInstallationRoutingPreference(context.Background(), "ext-1", "inst-1", nil)
		require.NoError(t, err)
		assert.Nil(t, installRepo.routingQualityByID["inst-1"])
	})
}

func TestService_SetInstallationContentCaptureMode(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())
	mode := func(s string) *string { return &s }

	t.Run("persists a valid mode", func(t *testing.T) {
		require.NoError(t, svc.SetInstallationContentCaptureMode(context.Background(), "ext-1", "inst-1", mode("hashed")))
		require.NotNil(t, installRepo.contentCaptureModeByID["inst-1"])
		assert.Equal(t, "hashed", *installRepo.contentCaptureModeByID["inst-1"])
	})

	t.Run("nil clears the override", func(t *testing.T) {
		require.NoError(t, svc.SetInstallationContentCaptureMode(context.Background(), "ext-1", "inst-1", nil))
		assert.Nil(t, installRepo.contentCaptureModeByID["inst-1"])
	})

	// DB has a CHECK, but in-process validation avoids a 500, and an
	// unrecognised mode would silently read back as 'off'.
	t.Run("rejects an unknown mode without writing", func(t *testing.T) {
		err := svc.SetInstallationContentCaptureMode(context.Background(), "ext-1", "inst-2", mode("verbose"))
		require.ErrorIs(t, err, auth.ErrInvalidCaptureMode)
		_, written := installRepo.contentCaptureModeByID["inst-2"]
		assert.False(t, written)
	})
}

func TestService_SetInstallationFlagOverrides(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())

	t.Run("persists a registered override", func(t *testing.T) {
		set := flags.Overrides{Bools: map[flags.Key]bool{flags.KeyTurnSignalCapture: false}}
		require.NoError(t, svc.SetInstallationFlagOverrides(context.Background(), "ext-1", "inst-1", set))
		assert.Equal(t, set, installRepo.flagOverridesByID["inst-1"])
	})

	t.Run("an empty set clears every override", func(t *testing.T) {
		require.NoError(t, svc.SetInstallationFlagOverrides(context.Background(), "ext-1", "inst-1", flags.Overrides{}))
		assert.True(t, installRepo.flagOverridesByID["inst-1"].IsEmpty())
	})

	// Overrides built directly from map literals skip ParseOverrides' validation,
	// so the Service re-checks. Persisting an unregistered key would store a value
	// the read path then rejects, disabling every override for that org.
	t.Run("rejects an unregistered key without writing", func(t *testing.T) {
		bad := flags.Overrides{Bools: map[flags.Key]bool{flags.Key("not_a_flag"): true}}
		err := svc.SetInstallationFlagOverrides(context.Background(), "ext-1", "inst-2", bad)
		require.ErrorIs(t, err, auth.ErrFlagNotOverridable)
		_, written := installRepo.flagOverridesByID["inst-2"]
		assert.False(t, written)
	})
}

func TestService_FlagOverridesDisabledEscapeHatch(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	newSvc := func() *auth.Service {
		return auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())
	}

	assert.False(t, newSvc().FlagOverridesDisabled(), "overrides are honored by default")
	assert.True(t, newSvc().WithFlagOverridesDisabled(true).FlagOverridesDisabled())
}

// A zero-row update (stale / soft-deleted / cross-tenant id) surfaces from the
// repo as ErrInstallationNotFound. Every Set* method must propagate it AND must
// not invalidate the cache — otherwise the write looks successful and the next
// requests would reload an unchanged row, the silent-no-op the rows-affected
// guard exists to prevent. Each method invalidates independently, so each is
// asserted independently.
func TestService_SetInstallation_NotFoundDoesNotInvalidate(t *testing.T) {
	quality := 0.6
	cases := []struct {
		name string
		call func(context.Context, *auth.Service) error
	}{
		{"ExcludedModels", func(ctx context.Context, svc *auth.Service) error {
			_, err := svc.SetInstallationExcludedModels(ctx, "ext-1", "missing-inst", []string{"opus"}, nil)
			return err
		}},
		{"ExcludedProviders", func(ctx context.Context, svc *auth.Service) error {
			_, err := svc.SetInstallationExcludedProviders(ctx, "ext-1", "missing-inst", []string{"openai"}, nil)
			return err
		}},
		{"RoutingPreference", func(ctx context.Context, svc *auth.Service) error {
			return svc.SetInstallationRoutingPreference(ctx, "ext-1", "missing-inst", &quality)
		}},
		{"SubscriptionRoutingDisabled", func(ctx context.Context, svc *auth.Service) error {
			return svc.SetInstallationSubscriptionRoutingDisabled(ctx, "ext-1", "missing-inst", true)
		}},
		{"ContentCaptureMode", func(ctx context.Context, svc *auth.Service) error {
			mode := "off"
			return svc.SetInstallationContentCaptureMode(ctx, "ext-1", "missing-inst", &mode)
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := newRecordingAPIKeyCache()
			installRepo := &fakeInstallationRepository{updateErr: auth.ErrInstallationNotFound}
			svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, cache, nil, frozenClock())

			err := tc.call(context.Background(), svc)
			require.ErrorIs(t, err, auth.ErrInstallationNotFound)
			assert.Empty(t, cache.invalidationSnapshot(),
				"a no-op update must not invalidate the cache — nothing changed to pick up")
		})
	}
}

type recordingNotifier struct {
	mu  sync.Mutex
	ids []string
}

func (n *recordingNotifier) NotifyInstallationChanged(installationID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ids = append(n.ids, installationID)
}

func (n *recordingNotifier) snapshot() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]string, len(n.ids))
	copy(out, n.ids)
	return out
}

func TestService_WriteHooksInvalidateAndNotify(t *testing.T) {
	// Each per-installation write must drop the cached entries for that
	// installation AND publish a NOTIFY so peer replicas do the same. The
	// 5-min TTL is the safety net, not the steady-state behavior — without
	// these hooks the dashboard's "save" button is a lie for up to 5 minutes.
	const installID = "inst-A"

	makeSvc := func() (*auth.Service, *recordingAPIKeyCache, *recordingNotifier) {
		cache := newRecordingAPIKeyCache()
		// Pre-populate so InvalidateInstallation has something to drop.
		cache.Set("hash-A", auth.CachedKey{
			APIKey:       &auth.APIKey{ID: "k1"},
			Installation: &auth.Installation{ID: installID},
		})
		nf := &recordingNotifier{}
		installRepo := &fakeInstallationRepository{}
		extRepo := &fakeExternalAPIKeyRepo{}
		apiKeyRepo := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}
		svc := auth.NewService(installRepo, apiKeyRepo, extRepo, nil, cache, nil, frozenClock()).
			WithInstallationChangeNotifier(nf)
		return svc, cache, nf
	}

	t.Run("SetInstallationExcludedModels", func(t *testing.T) {
		svc, cache, nf := makeSvc()
		_, err := svc.SetInstallationExcludedModels(context.Background(), "ext-1", installID, []string{"gpt-4o"}, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{installID}, cache.invalidationSnapshot(),
			"excluded-model writes must call cache.InvalidateInstallation so the next request sees the new list")
		assert.Equal(t, []string{installID}, nf.snapshot(),
			"excluded-model writes must publish NOTIFY so peer replicas drop their cache too")
	})

	t.Run("SetInstallationRoutingPreference", func(t *testing.T) {
		svc, cache, nf := makeSvc()
		quality := 0.6
		err := svc.SetInstallationRoutingPreference(context.Background(), "ext-1", installID, &quality)
		require.NoError(t, err)
		assert.Equal(t, []string{installID}, cache.invalidationSnapshot(),
			"routing-preference writes must drop the cached installation so the next request sees the new dial")
		assert.Equal(t, []string{installID}, nf.snapshot(),
			"routing-preference writes must publish NOTIFY so peer replicas drop their cache too")
	})

	t.Run("SetInstallationShowModelSelectionReasoning", func(t *testing.T) {
		svc, cache, nf := makeSvc()
		err := svc.SetInstallationShowModelSelectionReasoning(context.Background(), "ext-1", installID, true)
		require.NoError(t, err)
		assert.Equal(t, []string{installID}, cache.invalidationSnapshot())
		assert.Equal(t, []string{installID}, nf.snapshot())
	})

	t.Run("UpsertExternalAPIKey", func(t *testing.T) {
		svc, cache, nf := makeSvc()
		_, err := svc.UpsertExternalAPIKey(context.Background(), installID, auth.UpsertExternalAPIKeyParams{
			Provider: "anthropic",
			RawKey:   "sk-abc",
		})
		require.NoError(t, err)
		assert.Equal(t, []string{installID}, cache.invalidationSnapshot(),
			"BYOK upsert must drop the cached ExternalKeys so the new credential is picked up on the next request, not in 5 minutes")
		assert.Equal(t, []string{installID}, nf.snapshot())
	})

	t.Run("DeleteExternalAPIKey", func(t *testing.T) {
		svc, cache, nf := makeSvc()
		err := svc.DeleteExternalAPIKey(context.Background(), installID, "ekid-1")
		require.NoError(t, err)
		assert.Equal(t, []string{installID}, cache.invalidationSnapshot())
		assert.Equal(t, []string{installID}, nf.snapshot())
	})

	t.Run("DeleteAPIKey", func(t *testing.T) {
		svc, cache, nf := makeSvc()
		err := svc.DeleteAPIKey(context.Background(), installID, "k1")
		require.NoError(t, err)
		assert.Equal(t, []string{installID}, cache.invalidationSnapshot(),
			"DeleteAPIKey must call cache.InvalidateInstallation so the deleted key cannot "+
				"authenticate for up to the 5-min positive cache TTL after revocation")
		assert.Equal(t, []string{installID}, nf.snapshot(),
			"DeleteAPIKey must publish NOTIFY so peer replicas also drop the deleted key immediately")
	})
}

func TestService_SetExternalAPIKey_InvalidatesWheneverTheUpdateMayHaveWritten(t *testing.T) {
	const installID = "inst-A"
	decryptErr := errors.New("decrypt updated key")
	calls := []struct {
		name string
		call func(context.Context, *auth.Service) error
	}{
		{"ModelAliases", func(ctx context.Context, svc *auth.Service) error {
			_, err := svc.SetExternalAPIKeyModelAliases(ctx, installID, "ekid-1", nil, nil)
			return err
		}},
		{"FundingPriority", func(ctx context.Context, svc *auth.Service) error {
			_, err := svc.SetExternalAPIKeyFundingPriority(ctx, installID, "ekid-1", auth.FundingPriorityKeyFirst)
			return err
		}},
	}
	for _, repoErr := range []struct {
		err             error
		wantInvalidated bool
	}{
		{decryptErr, true},
		{auth.ErrExternalAPIKeyNotFound, false},
	} {
		for _, tc := range calls {
			t.Run(tc.name+"/"+repoErr.err.Error(), func(t *testing.T) {
				cache := newRecordingAPIKeyCache()
				nf := &recordingNotifier{}
				svc := auth.NewService(&fakeInstallationRepository{}, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
					&fakeExternalAPIKeyRepo{err: repoErr.err}, nil, cache, nil, frozenClock()).
					WithInstallationChangeNotifier(nf)

				require.ErrorIs(t, tc.call(context.Background(), svc), repoErr.err)
				if repoErr.wantInvalidated {
					assert.Equal(t, []string{installID}, cache.invalidationSnapshot(),
						"an error after the UPDATE ran must still drop the cached external keys")
					assert.Equal(t, []string{installID}, nf.snapshot())
					return
				}
				assert.Empty(t, cache.invalidationSnapshot(), "a zero-row update changed nothing to reload")
				assert.Empty(t, nf.snapshot())
			})
		}
	}
}

type fakeClusterModelListRepo struct {
	lists []auth.ClusterModelList
	err   error
}

func (f *fakeClusterModelListRepo) GetForAPIKey(ctx context.Context, apiKeyID string) ([]auth.ClusterModelList, error) {
	return f.lists, f.err
}

func TestService_VerifyAPIKey_ClusterModelListFetchErrorSkipsCache(t *testing.T) {
	rawToken := "rk_cluster_list_error"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{ID: "install_cml", ExternalID: "org_cml", Name: "cml-tenant"}
	wantKey := &auth.APIKey{ID: "key_cml", InstallationID: wantInstall.ID, ExternalID: wantInstall.ExternalID, KeyHash: keyHash}

	cache := newRecordingAPIKeyCache()
	apiKeys := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{keyHash: {apiKey: wantKey, installation: wantInstall}}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		apiKeys,
		nil,
		nil,
		cache,
		nil,
		frozenClock(),
	).WithClusterModelLists(&fakeClusterModelListRepo{err: errors.New("cluster list repo unavailable")})

	_, _, _, lists, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err, "a cluster model list fetch error must not fail authentication")
	assert.Nil(t, lists, "a failed fetch must serve artifact-default routing (nil lists)")
	assert.Empty(t, cache.setSnapshot(),
		"a transient cluster-list fetch error must NOT be cached, so the next request retries")
}

func TestService_VerifyAPIKey_ExternalKeyFetchErrorSkipsCache(t *testing.T) {
	rawToken := "rk_extkey_fetch_error"
	keyHash := auth.HashAPIKeySHA256(rawToken)
	wantInstall := &auth.Installation{ID: "install_extskip", ExternalID: "org_extskip", Name: "extskip-tenant"}
	wantKey := &auth.APIKey{ID: "key_extskip", InstallationID: wantInstall.ID, ExternalID: wantInstall.ExternalID, KeyHash: keyHash}
	externalKey := &auth.ExternalAPIKey{
		ID:             "ext-skip-1",
		InstallationID: wantInstall.ID,
		Provider:       "openai",
		Plaintext:      []byte("sk-openai-test"),
	}

	cache := newRecordingAPIKeyCache()
	fakeExternal := &fakeExternalAPIKeyRepo{err: errors.New("external key repo unavailable")}
	apiKeys := &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{keyHash: {apiKey: wantKey, installation: wantInstall}}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		apiKeys,
		fakeExternal,
		nil,
		cache,
		nil,
		frozenClock(),
	)

	_, _, externalKeys, _, err := svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err, "an external key fetch error must not fail authentication")
	assert.Nil(t, externalKeys, "a failed fetch serves this request without BYOK keys")
	assert.Empty(t, cache.setSnapshot(),
		"a transient external-key fetch error must NOT be cached, so the next request retries")

	fakeExternal.err = nil
	fakeExternal.keys = []*auth.ExternalAPIKey{externalKey}

	_, _, externalKeys, _, err = svc.VerifyAPIKey(context.Background(), rawToken)

	require.NoError(t, err)
	require.Len(t, externalKeys, 1,
		"once the external-key store recovers, the next request must get the installation's BYOK keys")
	assert.Equal(t, externalKey.ID, externalKeys[0].ID)
}

func TestService_SetInstallationPreferredProvider(t *testing.T) {
	installRepo := &fakeInstallationRepository{}
	svc := auth.NewService(installRepo, &fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}}, nil, nil, auth.NoOpAPIKeyCache{}, nil, frozenClock())

	allowed := map[string]struct{}{"anthropic": {}, "openrouter": {}}

	t.Run("persists provider scoped by external_id", func(t *testing.T) {
		err := svc.SetInstallationPreferredProvider(context.Background(), "ext-1", "inst-1", "openrouter", allowed)
		require.NoError(t, err)
		assert.Equal(t, "openrouter", installRepo.preferredProviderByID["inst-1"])
		assert.Equal(t, "ext-1", installRepo.preferredProviderExternalByID["inst-1"],
			"external_id must be propagated to the repo for cross-tenant scoping")
	})

	t.Run("rejects unknown provider with ErrUnknownProvider", func(t *testing.T) {
		err := svc.SetInstallationPreferredProvider(context.Background(), "ext-1", "inst-1", "acme-cloud", allowed)
		require.Error(t, err)
		assert.ErrorIs(t, err, auth.ErrUnknownProvider)
	})

	t.Run("empty provider clears the preference", func(t *testing.T) {
		err := svc.SetInstallationPreferredProvider(context.Background(), "ext-1", "inst-1", "", allowed)
		require.NoError(t, err)
		assert.Empty(t, installRepo.preferredProviderByID["inst-1"])
	})
}
