package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"
)

type raceTestInstallations struct {
	auth.InstallationRepository
}

func (raceTestInstallations) MarkFirstRequestServed(context.Context, string) error {
	return nil
}

type raceTestAPIKeys struct {
	auth.APIKeyRepository

	mu           sync.Mutex
	keyHash      string
	key          *auth.APIKey
	installation *auth.Installation
	deleted      bool
}

func (r *raceTestAPIKeys) GetActiveByHashWithInstallation(_ context.Context, keyHash string) (*auth.APIKey, *auth.Installation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deleted || keyHash != r.keyHash {
		return nil, nil, sql.ErrNoRows
	}
	keyCopy := *r.key
	instCopy := *r.installation
	return &keyCopy, &instCopy, nil
}

func (r *raceTestAPIKeys) SoftDelete(_ context.Context, installationID, id string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.deleted && r.key.InstallationID == installationID && r.key.ID == id {
		r.deleted = true
		return 1, nil
	}
	return 0, nil
}

func (r *raceTestAPIKeys) MarkUsed(context.Context, string) (bool, error) {
	return false, nil
}

type raceTestExternalKeys struct {
	auth.ExternalAPIKeyRepository

	once     sync.Once
	inFlight chan struct{}
	release  chan struct{}
}

func (r *raceTestExternalKeys) GetForInstallation(context.Context, string) ([]*auth.ExternalAPIKey, error) {
	r.once.Do(func() {
		close(r.inFlight)
		<-r.release
	})
	return nil, nil
}

// An early return must fail the test instead of leaving it waiting for a
// read that will never start. Unblock the reader even if deletion fails.
func waitForCacheRead(t *testing.T, inFlight <-chan struct{}, done <-chan error, release chan struct{}) func() {
	t.Helper()
	select {
	case <-inFlight:
	case err := <-done:
		t.Fatalf("verification returned before the cache fill read: %v", err)
	}
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	return resume
}

func TestVerifyAPIKeyDoesNotCacheRevokedKeyAcrossConcurrentDelete(t *testing.T) {
	ctx := context.Background()
	rawToken := auth.GenerateID(auth.ScopeRouting.TokenPrefix())
	keyHash := auth.HashAPIKeySHA256(rawToken)

	inst := &auth.Installation{ID: "inst-1", ExternalID: "ext-1"}
	key := &auth.APIKey{
		ID:             "key-1",
		InstallationID: inst.ID,
		KeyHash:        keyHash,
		Scope:          auth.ScopeRouting,
	}

	apiKeys := &raceTestAPIKeys{
		keyHash:      keyHash,
		key:          key,
		installation: inst,
	}
	extKeys := &raceTestExternalKeys{
		inFlight: make(chan struct{}),
		release:  make(chan struct{}),
	}
	cache := auth.NewLRUAPIKeyCache(10000, 50000, 5*time.Minute, 60*time.Second)
	svc := auth.NewService(
		raceTestInstallations{},
		apiKeys,
		extKeys,
		nil,
		cache,
		nil,
		time.Now,
	)

	// Start a verification request that reads the active key from Postgres and
	// pauses during the subsequent GetForInstallation lookup.
	firstErrCh := make(chan error, 1)
	go func() {
		_, _, _, _, err := svc.VerifyAPIKey(ctx, rawToken)
		firstErrCh <- err
	}()

	resume := waitForCacheRead(t, extKeys.inFlight, firstErrCh, extKeys.release)

	// Concurrently revoke the API key while the verification request is in flight.
	if err := svc.DeleteAPIKey(ctx, inst.ID, key.ID); err != nil {
		t.Fatalf("DeleteAPIKey failed: %v", err)
	}

	// Let the in-flight verification request resume and attempt to populate the cache.
	resume()
	if err := <-firstErrCh; err != nil {
		t.Fatalf("in-flight VerifyAPIKey unexpectedly failed: %v", err)
	}

	// Any subsequent request using the revoked token must be rejected, not served
	// from a stale positive cache entry.
	gotInst, gotKey, _, _, err := svc.VerifyAPIKey(ctx, rawToken)
	if !errors.Is(err, auth.ErrInvalidToken) {
		var gotInstID, gotKeyID string
		if gotInst != nil {
			gotInstID = gotInst.ID
		}
		if gotKey != nil {
			gotKeyID = gotKey.ID
		}
		t.Fatalf("post-revocation VerifyAPIKey returned inst=%q key=%q err=%v; want ErrInvalidToken (revoked key was cached in positive LRU)",
			gotInstID, gotKeyID, err)
	}
}

type raceHookAPIKeys struct {
	raceTestAPIKeys
	afterReadOnce sync.Once
	inFlight      chan struct{}
	release       chan struct{}
}

func (r *raceHookAPIKeys) GetActiveByHashWithInstallation(ctx context.Context, keyHash string) (*auth.APIKey, *auth.Installation, error) {
	k, inst, err := r.raceTestAPIKeys.GetActiveByHashWithInstallation(ctx, keyHash)
	if err == nil && r.inFlight != nil {
		r.afterReadOnce.Do(func() {
			close(r.inFlight)
			<-r.release
		})
	}
	return k, inst, err
}

func TestVerifyAnalyticsAPIKeyDoesNotCacheRevokedKeyAcrossConcurrentDelete(t *testing.T) {
	ctx := context.Background()
	rawToken := auth.GenerateID(auth.ScopeAnalyticsRead.TokenPrefix())
	keyHash := auth.HashAPIKeySHA256(rawToken)
	inst := &auth.Installation{ID: "inst-analytics-race-test"}
	apiKey := &auth.APIKey{
		ID:             "key-analytics-race-test",
		InstallationID: inst.ID,
		KeyHash:        keyHash,
		KeyPrefix:      rawToken[:8],
		KeySuffix:      rawToken[len(rawToken)-4:],
		Scope:          auth.ScopeAnalyticsRead,
	}

	apiKeys := &raceHookAPIKeys{
		raceTestAPIKeys: raceTestAPIKeys{
			keyHash:      keyHash,
			key:          apiKey,
			installation: inst,
		},
		inFlight: make(chan struct{}),
		release:  make(chan struct{}),
	}
	cache := auth.NewLRUAPIKeyCache(10000, 50000, 5*time.Minute, 60*time.Second)
	svc := auth.NewService(raceTestInstallations{}, apiKeys, nil, nil, cache, nil, time.Now)

	verifyDone := make(chan error, 1)
	go func() {
		_, _, err := svc.VerifyAnalyticsAPIKey(ctx, rawToken)
		verifyDone <- err
	}()

	resume := waitForCacheRead(t, apiKeys.inFlight, verifyDone, apiKeys.release)
	if err := svc.DeleteAPIKey(ctx, inst.ID, apiKey.ID); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}
	resume()

	if err := <-verifyDone; err != nil {
		t.Fatalf("in-flight VerifyAnalyticsAPIKey returned unexpected error: %v", err)
	}

	if _, _, err := svc.VerifyAnalyticsAPIKey(ctx, rawToken); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("revoked analytics API key accepted after DeleteAPIKey: err=%v, want %v", err, auth.ErrInvalidToken)
	}
}

func TestVerifySessionTokenDoesNotCacheRevokedIssuerAcrossConcurrentDelete(t *testing.T) {
	ctx := context.Background()
	f := newSessionIssuerFixture(t)
	token := f.sign(t, f.claims(), nil)
	cacheKey := auth.SessionIssuerKeyHash(f.kid)

	apiKeys := &raceTestAPIKeys{
		keyHash:      cacheKey,
		key:          f.apiKey,
		installation: f.inst,
	}
	extKeys := &raceTestExternalKeys{
		inFlight: make(chan struct{}),
		release:  make(chan struct{}),
	}
	cache := auth.NewLRUAPIKeyCache(10000, 50000, 5*time.Minute, 60*time.Second)
	svc := auth.NewService(
		raceTestInstallations{},
		apiKeys,
		extKeys,
		nil,
		cache,
		nil,
		func() time.Time { return sessionClock },
	)

	firstErrCh := make(chan error, 1)
	go func() {
		_, _, _, _, _, err := svc.VerifySessionToken(ctx, token, true)
		firstErrCh <- err
	}()

	resume := waitForCacheRead(t, extKeys.inFlight, firstErrCh, extKeys.release)
	if err := svc.DeleteAPIKey(ctx, f.inst.ID, f.apiKey.ID); err != nil {
		t.Fatalf("DeleteAPIKey failed: %v", err)
	}
	resume()

	if err := <-firstErrCh; err != nil {
		t.Fatalf("in-flight VerifySessionToken unexpectedly failed: %v", err)
	}

	if _, _, _, _, _, err := svc.VerifySessionToken(ctx, token, true); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("revoked session issuer accepted after DeleteAPIKey: err=%v, want %v", err, auth.ErrInvalidToken)
	}
}

func TestRecordingAPIKeyCacheRejectsOnlyStaleFills(t *testing.T) {
	cache := newRecordingAPIKeyCache()
	before := cache.Generation()
	cache.InvalidateInstallation("first")
	first := auth.CachedKey{Installation: &auth.Installation{ID: "first"}}
	second := auth.CachedKey{Installation: &auth.Installation{ID: "second"}}
	cache.SetIfFresh("stale", first, before)
	cache.SetIfFresh("other", second, before)
	cache.SetIfFresh("fresh", first, cache.Generation())
	for key, want := range map[string]bool{"stale": false, "other": true, "fresh": true} {
		if _, ok := cache.Get(key); ok != want {
			t.Errorf("Get(%q) hit = %v, want %v", key, ok, want)
		}
	}
}
