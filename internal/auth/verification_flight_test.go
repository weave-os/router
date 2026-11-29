package auth_test

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/auth"
)

type heldVerification struct {
	fakeAPIKeyRepository
	calls   atomic.Int32
	release chan struct{}
	revoked atomic.Bool
}

func (r *heldVerification) GetActiveByHashWithInstallation(ctx context.Context, _ string) (*auth.APIKey, *auth.Installation, error) {
	r.calls.Add(1)
	revoked := r.revoked.Load()
	select {
	case <-r.release:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	if revoked {
		return nil, nil, sql.ErrNoRows
	}
	return &auth.APIKey{ID: "key", InstallationID: "installation"}, &auth.Installation{ID: "installation"}, nil
}

func TestVerificationSharesColdFillAcrossWaiters(t *testing.T) {
	repo := new(heldVerification)
	svc := auth.NewService(&fakeInstallationRepository{}, repo, nil, nil, newRecordingAPIKeyCache(), nil, frozenClock())
	synctest.Test(t, func(t *testing.T) {
		repo.release = make(chan struct{})
		verify := func(ctx context.Context) error { _, _, _, _, err := svc.VerifyAPIKey(ctx, "rk_cold"); return err }
		leader, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		go func() { first <- verify(leader) }()
		synctest.Wait()
		const followers = 16
		results := make(chan error, followers)
		for range followers {
			go func() { results <- verify(t.Context()) }()
		}
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-first, context.Canceled)
		close(repo.release)
		for range followers {
			require.NoError(t, <-results)
		}
		require.EqualValues(t, 1, repo.calls.Load())
	})
}

func TestVerificationInvalidationRejectsOldFill(t *testing.T) {
	repo := new(heldVerification)
	svc := auth.NewService(&fakeInstallationRepository{}, repo, nil, nil, newRecordingAPIKeyCache(), nil, frozenClock())
	synctest.Test(t, func(t *testing.T) {
		repo.release = make(chan struct{})
		verify := func() error { _, _, _, _, err := svc.VerifyAPIKey(t.Context(), "rk_revoked"); return err }
		first := make(chan error, 1)
		go func() { first <- verify() }()
		synctest.Wait()
		repo.revoked.Store(true)
		svc.APIKeyInvalidator().InvalidateInstallation("installation")
		close(repo.release)
		require.ErrorIs(t, <-first, auth.ErrInvalidToken)
		require.ErrorIs(t, verify(), auth.ErrInvalidToken)
		require.EqualValues(t, 2, repo.calls.Load())
	})
}

func TestVerificationUnrelatedInvalidationSharesPendingLookup(t *testing.T) {
	repo := new(heldVerification)
	svc := auth.NewService(&fakeInstallationRepository{}, repo, nil, nil, newRecordingAPIKeyCache(), nil, frozenClock())
	synctest.Test(t, func(t *testing.T) {
		repo.release = make(chan struct{})
		results := make(chan error, 2)
		verify := func() { _, _, _, _, err := svc.VerifyAPIKey(t.Context(), "rk_pending"); results <- err }
		go verify()
		synctest.Wait()
		svc.APIKeyInvalidator().InvalidateInstallation("other")
		go verify()
		synctest.Wait()
		close(repo.release)
		require.NoError(t, <-results)
		require.NoError(t, <-results)
		require.EqualValues(t, 1, repo.calls.Load())
	})
}

func TestVerificationPlatformReusesCompletedFullEntry(t *testing.T) {
	repo := new(heldVerification)
	repo.release = make(chan struct{})
	close(repo.release)
	svc := auth.NewService(&fakeInstallationRepository{}, repo, &fakeExternalAPIKeyRepo{keys: []*auth.ExternalAPIKey{{Plaintext: []byte("fixture")}}}, nil, newRecordingAPIKeyCache(), nil, frozenClock())
	const token = "rk_completed"
	_, _, keys, _, err := svc.VerifyAPIKey(t.Context(), token)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	repo.revoked.Store(true)
	_, key, _, err := svc.VerifyPlatformAPIKey(t.Context(), token)
	require.NoError(t, err)
	require.Equal(t, "key", key.ID)
	require.EqualValues(t, 1, repo.calls.Load())
}

func TestVerificationPlatformFreshness(t *testing.T) {
	for _, full := range []bool{false, true} {
		repo := new(heldVerification)
		repo.release = make(chan struct{})
		close(repo.release)
		var elapsed atomic.Int64
		svc := auth.NewService(&fakeInstallationRepository{}, repo, nil, nil, newRecordingAPIKeyCache(), nil, func() time.Time { return time.Unix(0, elapsed.Load()) })
		const token = "rk_freshness"
		if full {
			_, _, _, _, err := svc.VerifyAPIKey(t.Context(), token)
			require.NoError(t, err)
		} else {
			_, _, _, err := svc.VerifyPlatformAPIKey(t.Context(), token)
			require.NoError(t, err)
		}
		repo.revoked.Store(true)
		elapsed.Store(int64(30*time.Second - time.Nanosecond))
		_, _, _, err := svc.VerifyPlatformAPIKey(t.Context(), token)
		require.NoError(t, err)
		elapsed.Add(1)
		_, _, _, err = svc.VerifyPlatformAPIKey(t.Context(), token)
		require.ErrorIs(t, err, auth.ErrInvalidToken)
		require.EqualValues(t, 2, repo.calls.Load())
	}
}

type changingVerification struct {
	heldVerification
	invalidate func(string)
}

func (r *changingVerification) GetActiveByHashWithInstallation(ctx context.Context, hash string) (*auth.APIKey, *auth.Installation, error) {
	k, i, err := r.heldVerification.GetActiveByHashWithInstallation(ctx, hash)
	if err == nil && r.calls.Load() <= 2 {
		r.invalidate(i.ID)
	}
	return k, i, err
}

func TestVerificationBoundsInvalidationRetries(t *testing.T) {
	repo := new(changingVerification)
	repo.release = make(chan struct{})
	close(repo.release)
	svc := auth.NewService(&fakeInstallationRepository{}, repo, nil, nil, newRecordingAPIKeyCache(), nil, frozenClock())
	repo.invalidate = svc.APIKeyInvalidator().InvalidateInstallation
	_, key, _, _, err := svc.VerifyAPIKey(t.Context(), "rk_changing")
	require.Error(t, err)
	require.NotErrorIs(t, err, auth.ErrInvalidToken)
	require.Nil(t, key)
	require.EqualValues(t, 2, repo.calls.Load())
	_, _, _, _, err = svc.VerifyAPIKey(t.Context(), "rk_changing")
	require.NoError(t, err)
	require.EqualValues(t, 3, repo.calls.Load())
}

type heldExternal struct {
	fakeExternalAPIKeyRepo
	started chan struct{}
	release chan struct{}
}

func (r *heldExternal) GetForInstallation(ctx context.Context, _ string) ([]*auth.ExternalAPIKey, error) {
	close(r.started)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.release:
		return []*auth.ExternalAPIKey{{ID: "upstream", Plaintext: []byte("fixture")}}, nil
	}
}

type countedLists struct {
	auth.ClusterModelListRepository
	calls atomic.Int32
}

func (r *countedLists) GetForAPIKey(context.Context, string) ([]auth.ClusterModelList, error) {
	r.calls.Add(1)
	return []auth.ClusterModelList{{ClusterLabel: "fixture"}}, nil
}

func TestVerificationPlatformDoesNotJoinCredentialFill(t *testing.T) {
	repo := new(heldVerification)
	external := new(heldExternal)
	lists := new(countedLists)
	cache := newRecordingAPIKeyCache()
	svc := auth.NewService(&fakeInstallationRepository{}, repo, external, nil, cache, nil, frozenClock()).WithClusterModelLists(lists)
	synctest.Test(t, func(t *testing.T) {
		repo.release = make(chan struct{})
		close(repo.release)
		external.started, external.release = make(chan struct{}), make(chan struct{})
		const token = "rk_modes"
		full := make(chan []*auth.ExternalAPIKey, 1)
		go func() { _, _, keys, _, _ := svc.VerifyAPIKey(t.Context(), token); full <- keys }()
		<-external.started
		synctest.Wait()
		require.EqualValues(t, 1, lists.calls.Load(), "list read must run while external read is blocked")
		_, _, platformLists, err := svc.VerifyPlatformAPIKey(t.Context(), token)
		require.NoError(t, err)
		require.Len(t, platformLists, 1)
		sets := cache.setSnapshot()
		require.Len(t, sets, 1)
		require.Empty(t, sets[0].entry.ExternalKeys)
		close(external.release)
		require.Len(t, <-full, 1)
		require.EqualValues(t, 2, repo.calls.Load())
	})
}
