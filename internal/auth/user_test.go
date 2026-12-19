package auth_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeUserRepo struct {
	mu                  sync.Mutex
	upserts             []auth.UpsertUserParams
	accountUpserts      []auth.UpsertUserByAccountUUIDParams
	subjectUpserts      []auth.UpsertUserByCredentialSubjectParams
	unidentifiedUpserts []auth.UpsertUserByUnidentifiedKeyParams
	user                *auth.User
	err                 error
}

func (f *fakeUserRepo) UpsertByEmail(ctx context.Context, params auth.UpsertUserParams) (*auth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, params)
	if f.err != nil {
		return nil, f.err
	}
	return f.user, nil
}

func (f *fakeUserRepo) UpsertByAccountUUID(ctx context.Context, params auth.UpsertUserByAccountUUIDParams) (*auth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accountUpserts = append(f.accountUpserts, params)
	if f.err != nil {
		return nil, f.err
	}
	return f.user, nil
}

func (f *fakeUserRepo) UpsertByCredentialSubject(ctx context.Context, params auth.UpsertUserByCredentialSubjectParams) (*auth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subjectUpserts = append(f.subjectUpserts, params)
	if f.err != nil {
		return nil, f.err
	}
	return f.user, nil
}

func (f *fakeUserRepo) UpsertByUnidentifiedKey(ctx context.Context, params auth.UpsertUserByUnidentifiedKeyParams) (*auth.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unidentifiedUpserts = append(f.unidentifiedUpserts, params)
	if f.err != nil {
		return nil, f.err
	}
	return f.user, nil
}

func (f *fakeUserRepo) Get(ctx context.Context, id string) (*auth.User, error) {
	return nil, errors.New("not used by these tests")
}

func (f *fakeUserRepo) ListForInstallation(ctx context.Context, installationID string) ([]*auth.User, error) {
	return nil, errors.New("not used by these tests")
}

func makeServiceWithUsers(t *testing.T, users auth.UserRepository) *auth.Service {
	t.Helper()
	return auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		users,
		auth.NoOpAPIKeyCache{},
		nil,
		frozenClock(),
	)
}

func TestResolveAndStashUser_UpsertsAndStashesID(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-42", InstallationID: "inst-1", Email: "alice@example.com"}}
	svc := makeServiceWithUsers(t, repo)

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "claude-acct-9", "")

	require.Len(t, repo.upserts, 1)
	assert.Equal(t, "inst-1", repo.upserts[0].InstallationID)
	assert.Equal(t, "alice@example.com", repo.upserts[0].Email)
	require.NotNil(t, repo.upserts[0].ClaudeAccountUUID)
	assert.Equal(t, "claude-acct-9", *repo.upserts[0].ClaudeAccountUUID)
	assert.Equal(t, "user-42", auth.UserIDFrom(ctx))
}

func TestResolveAndStashUser_NoIdentitySignalIsNoOp(t *testing.T) {
	repo := &fakeUserRepo{}
	svc := makeServiceWithUsers(t, repo)

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "", "", "")

	assert.Empty(t, repo.upserts)
	assert.Empty(t, repo.accountUpserts)
	assert.Empty(t, auth.UserIDFrom(ctx))
}

func TestResolveAndStashUser_AccountUUIDOnlyUsesAccountUpsert(t *testing.T) {
	// Claude CLI v2.1.x packs only {device_id, account_uuid, session_id}
	// into metadata.user_id — no email. Per-seat attribution must still
	// work via the account_uuid-keyed upsert path.
	repo := &fakeUserRepo{user: &auth.User{ID: "user-9", InstallationID: "inst-1"}}
	svc := makeServiceWithUsers(t, repo)

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "", "2c2aace8-82e9-4cb1-8d1f-2f822da43177", "")

	assert.Empty(t, repo.upserts, "email-empty input must NOT call UpsertByEmail")
	require.Len(t, repo.accountUpserts, 1)
	assert.Equal(t, "inst-1", repo.accountUpserts[0].InstallationID)
	assert.Equal(t, "2c2aace8-82e9-4cb1-8d1f-2f822da43177", repo.accountUpserts[0].ClaudeAccountUUID)
	assert.Equal(t, "user-9", auth.UserIDFrom(ctx))
}

func TestResolveAndStashUser_EmailPathBeatsAccountUUIDPath(t *testing.T) {
	// When both signals are present, email is the canonical key and the
	// account_uuid rides along as enrichment on the email-keyed row.
	// Using UpsertByAccountUUID here would create a duplicate seat.
	repo := &fakeUserRepo{user: &auth.User{ID: "user-3"}}
	svc := makeServiceWithUsers(t, repo)

	svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "2c2aace8-82e9-4cb1-8d1f-2f822da43177", "")

	require.Len(t, repo.upserts, 1)
	assert.Empty(t, repo.accountUpserts, "email-present input must NOT call UpsertByAccountUUID")
	require.NotNil(t, repo.upserts[0].ClaudeAccountUUID)
	assert.Equal(t, "2c2aace8-82e9-4cb1-8d1f-2f822da43177", *repo.upserts[0].ClaudeAccountUUID)
}

func TestResolveAndStashUser_NoInstallationIsNoOp(t *testing.T) {
	repo := &fakeUserRepo{}
	svc := makeServiceWithUsers(t, repo)

	ctx := svc.ResolveAndStashUser(context.Background(), "", "alice@example.com", "", "")

	assert.Empty(t, repo.upserts)
	assert.Empty(t, auth.UserIDFrom(ctx))
}

func TestResolveAndStashUser_OmitsClaudeAccountWhenEmpty(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	svc := makeServiceWithUsers(t, repo)

	svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	require.Len(t, repo.upserts, 1)
	assert.Nil(t, repo.upserts[0].ClaudeAccountUUID)
}

func TestResolveAndStashUser_PropagatesDisplayNameOnEmailPath(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	svc := makeServiceWithUsers(t, repo)

	svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "Alice Liddell")

	require.Len(t, repo.upserts, 1)
	require.NotNil(t, repo.upserts[0].DisplayName)
	assert.Equal(t, "Alice Liddell", *repo.upserts[0].DisplayName)
}

func TestResolveAndStashUser_PropagatesDisplayNameOnAccountUUIDPath(t *testing.T) {
	// Claude CLI v2.1.x ships only account_uuid in metadata.user_id, but the
	// X-Weave-User-Name header still carries the git user.name. The display
	// name must reach the account-uuid-keyed upsert so the dashboard has a
	// human-readable label even when email is NULL.
	repo := &fakeUserRepo{user: &auth.User{ID: "user-9"}}
	svc := makeServiceWithUsers(t, repo)

	svc.ResolveAndStashUser(context.Background(), "inst-1", "", "2c2aace8-82e9-4cb1-8d1f-2f822da43177", "Alice Liddell")

	require.Len(t, repo.accountUpserts, 1)
	require.NotNil(t, repo.accountUpserts[0].DisplayName)
	assert.Equal(t, "Alice Liddell", *repo.accountUpserts[0].DisplayName)
}

func TestResolveAndStashUser_OmitsDisplayNameWhenEmpty(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	svc := makeServiceWithUsers(t, repo)

	svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	require.Len(t, repo.upserts, 1)
	assert.Nil(t, repo.upserts[0].DisplayName, "empty header must map to nil so COALESCE preserves any existing row value")
}

func TestResolveAndStashUser_RepoErrorDoesNotPropagate(t *testing.T) {
	repo := &fakeUserRepo{err: errors.New("db down")}
	svc := makeServiceWithUsers(t, repo)

	// Must return the original ctx unchanged so the request still proceeds.
	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Empty(t, auth.UserIDFrom(ctx))
}

func TestResolveAndStashUser_NilUsersIsNoOp(t *testing.T) {
	svc := makeServiceWithUsers(t, nil)

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Empty(t, auth.UserIDFrom(ctx))
}

func TestResolveAndStashUser_CacheHitSkipsRepo(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	cache := auth.NewLRUUserCache(8, 5*time.Minute)
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		cache,
		frozenClock(),
	)

	// First call hits repo and populates cache.
	ctx1 := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")
	require.Equal(t, "user-1", auth.UserIDFrom(ctx1))
	require.Len(t, repo.upserts, 1)

	// Second call must hit cache and skip the upsert entirely.
	ctx2 := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")
	assert.Equal(t, "user-1", auth.UserIDFrom(ctx2))
	assert.Len(t, repo.upserts, 1, "cache hit must not call repo.Upsert again")
}

func TestLRUUserCache_KeysIncludeInstallation(t *testing.T) {
	cache := auth.NewLRUUserCache(8, time.Minute)
	cache.Set("inst-A", "alice@example.com", "user-1")
	cache.Set("inst-B", "alice@example.com", "user-2")

	got, ok := cache.Get("inst-A", "alice@example.com")
	require.True(t, ok)
	assert.Equal(t, "user-1", got)

	got, ok = cache.Get("inst-B", "alice@example.com")
	require.True(t, ok)
	assert.Equal(t, "user-2", got)

	_, ok = cache.Get("inst-C", "alice@example.com")
	assert.False(t, ok, "unrelated installation must miss")
}

type fakeUserClusterListRepo struct {
	mu    sync.Mutex
	calls int
	lists []auth.UserClusterModelList
	err   error
}

func (f *fakeUserClusterListRepo) GetForUser(ctx context.Context, routerUserID string) ([]auth.UserClusterModelList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.lists, nil
}

func (f *fakeUserClusterListRepo) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestResolveAndStashUser_StashesUserClusterLists(t *testing.T) {
	users := &fakeUserRepo{user: &auth.User{ID: "user-42", InstallationID: "inst-1", Email: "alice@example.com"}}
	clusters := &fakeUserClusterListRepo{lists: []auth.UserClusterModelList{
		{RouterUserID: "user-42", ClusterLabel: "balanced", Models: []string{"a", "b"}},
	}}
	svc := makeServiceWithUsers(t, users).
		WithUserClusterModelLists(clusters, auth.NewLRUUserClusterListCache(10, time.Minute))

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Equal(t, "user-42", auth.UserIDFrom(ctx))
	assert.Equal(t, map[string][]string{"balanced": {"a", "b"}}, auth.UserClusterModelListsFrom(ctx))
}

// The user-identity cache short-circuits before the upsert, so the selection
// load must happen on that path too — otherwise a warm cache silently drops
// every user's per-cluster selection.
func TestResolveAndStashUser_StashesClusterListsOnIdentityCacheHit(t *testing.T) {
	users := &fakeUserRepo{user: &auth.User{ID: "user-42", InstallationID: "inst-1", Email: "alice@example.com"}}
	clusters := &fakeUserClusterListRepo{lists: []auth.UserClusterModelList{
		{RouterUserID: "user-42", ClusterLabel: "fast", Models: []string{"haiku"}},
	}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		users,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(10, time.Minute),
		frozenClock(),
	).WithUserClusterModelLists(clusters, auth.NewLRUUserClusterListCache(10, time.Minute))

	// First call populates the identity cache.
	_ = svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")
	require.Len(t, users.upserts, 1)

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Len(t, users.upserts, 1, "second call must hit the identity cache")
	assert.Equal(t, "user-42", auth.UserIDFrom(ctx))
	assert.Equal(t, map[string][]string{"fast": {"haiku"}}, auth.UserClusterModelListsFrom(ctx),
		"the cache-hit path must still carry the user's cluster selections")
}

// Fail-open: a transient DB error serves the request on default routing rather
// than failing an authenticated request, and must not be cached.
func TestResolveAndStashUser_ClusterListFetchErrorFailsOpenAndIsNotCached(t *testing.T) {
	users := &fakeUserRepo{user: &auth.User{ID: "user-42", InstallationID: "inst-1", Email: "alice@example.com"}}
	clusters := &fakeUserClusterListRepo{err: errors.New("db down")}
	svc := makeServiceWithUsers(t, users).
		WithUserClusterModelLists(clusters, auth.NewLRUUserClusterListCache(10, time.Minute))

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Equal(t, "user-42", auth.UserIDFrom(ctx), "the request must still be served")
	assert.Nil(t, auth.UserClusterModelListsFrom(ctx))

	_ = svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")
	assert.Equal(t, 2, clusters.callCount(), "an errored fetch must not be cached")
}

// A successful empty result IS cached — the common case must not re-query.
func TestResolveAndStashUser_EmptyClusterListsAreCached(t *testing.T) {
	users := &fakeUserRepo{user: &auth.User{ID: "user-42", InstallationID: "inst-1", Email: "alice@example.com"}}
	clusters := &fakeUserClusterListRepo{}
	svc := makeServiceWithUsers(t, users).
		WithUserClusterModelLists(clusters, auth.NewLRUUserClusterListCache(10, time.Minute))

	_ = svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")
	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Nil(t, auth.UserClusterModelListsFrom(ctx))
	assert.Equal(t, 1, clusters.callCount(), "an empty result must be cached, not re-fetched")
}

// Unwired repo (the default) must behave exactly as before.
func TestResolveAndStashUser_NoClusterRepoStashesNothing(t *testing.T) {
	users := &fakeUserRepo{user: &auth.User{ID: "user-42", InstallationID: "inst-1", Email: "alice@example.com"}}
	svc := makeServiceWithUsers(t, users)

	ctx := svc.ResolveAndStashUser(context.Background(), "inst-1", "alice@example.com", "", "")

	assert.Equal(t, "user-42", auth.UserIDFrom(ctx))
	assert.Nil(t, auth.UserClusterModelListsFrom(ctx))
}

func TestResolveAndStashKeyOwner_UpsertsBySubjectAndCaches(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-owner"}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(8, 5*time.Minute),
		frozenClock(),
	)

	ctx := svc.ResolveAndStashKeyOwner(context.Background(), "inst-1", "61f77e74-0000-4000-8000-000000000001", "Alice Liddell")
	require.Equal(t, "user-owner", auth.UserIDFrom(ctx))
	require.Len(t, repo.subjectUpserts, 1)
	assert.Equal(t, "inst-1", repo.subjectUpserts[0].InstallationID)
	assert.Equal(t, "61f77e74-0000-4000-8000-000000000001", repo.subjectUpserts[0].CredentialSubjectID)
	require.NotNil(t, repo.subjectUpserts[0].DisplayName)
	assert.Equal(t, "Alice Liddell", *repo.subjectUpserts[0].DisplayName)
	assert.Empty(t, repo.upserts)
	assert.Empty(t, repo.accountUpserts)

	ctx = svc.ResolveAndStashKeyOwner(context.Background(), "inst-1", "61f77e74-0000-4000-8000-000000000001", "")
	assert.Equal(t, "user-owner", auth.UserIDFrom(ctx))
	assert.Len(t, repo.subjectUpserts, 1, "cache hit must not upsert again")
}

func TestResolveAndStashKeyOwner_SubjectCacheIsSeparateFromAccountCache(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(8, 5*time.Minute),
		frozenClock(),
	)
	const sharedUUID = "2c2aace8-82e9-4cb1-8d1f-2f822da43177"

	svc.ResolveAndStashUser(context.Background(), "inst-1", "", sharedUUID, "")
	svc.ResolveAndStashKeyOwner(context.Background(), "inst-1", sharedUUID, "")

	assert.Len(t, repo.accountUpserts, 1)
	assert.Len(t, repo.subjectUpserts, 1, "an account-UUID cache entry must not answer a credential-subject lookup")
}

func TestResolveAndStashKeyOwner_RepoErrorLeavesRequestUnattributed(t *testing.T) {
	repo := &fakeUserRepo{err: errors.New("db down")}
	svc := makeServiceWithUsers(t, repo)

	ctx := svc.ResolveAndStashKeyOwner(context.Background(), "inst-1", "61f77e74-0000-4000-8000-000000000001", "")

	assert.Empty(t, auth.UserIDFrom(ctx))
}

type fakeSubjectEmailLookup struct {
	mu     sync.Mutex
	emails map[string]string
	err    error
	calls  int
}

func (f *fakeSubjectEmailLookup) GetCredentialSubject(context.Context, string, string) (*auth.CredentialSubject, error) {
	return nil, sql.ErrNoRows
}

func (f *fakeSubjectEmailLookup) GetSubscriberForEmail(context.Context, string, string) (string, error) {
	return "", sql.ErrNoRows
}

func (f *fakeSubjectEmailLookup) GetEmailForSubject(_ context.Context, installationID, subjectID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	email, ok := f.emails[installationID+":"+subjectID]
	if !ok {
		return "", sql.ErrNoRows
	}
	return email, nil
}

func TestResolveUserIdentityFromContext_PersonalKeyResolvesOwnerEmailForUUIDOnlyCaller(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-email-1", InstallationID: "inst-1", Email: "alice@example.com"}}
	subjects := &fakeSubjectEmailLookup{
		emails: map[string]string{"inst-1:subj-1": "alice@example.com"},
	}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(8, 5*time.Minute),
		frozenClock(),
	).WithCredentialSubjectLookup(subjects)
	inst := &auth.Installation{ID: "inst-1"}
	key := &auth.APIKey{ID: "key-1", CredentialSubjectID: "subj-1"}

	ctx := auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{
		AccountID: "00000000-0000-4000-8000-000000000042",
	})

	require.Equal(t, "user-email-1", auth.UserIDFrom(ctx))
	require.Len(t, repo.upserts, 1)
	assert.Equal(t, "alice@example.com", repo.upserts[0].Email)
	assert.Nil(t, repo.upserts[0].ClaudeAccountUUID, "client-supplied account UUID must not be passed to email merge when email came from the personal key")
	assert.Empty(t, repo.accountUpserts)
	assert.Empty(t, repo.subjectUpserts)

	// Second UUID-only request with the same personal key hits both the subject-email and user caches.
	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{
		AccountID: "00000000-0000-4000-8000-000000000043",
	})
	require.Equal(t, "user-email-1", auth.UserIDFrom(ctx))
	assert.Equal(t, 1, subjects.calls, "resolved subject email must be cached")
	assert.Len(t, repo.upserts, 1, "email user cache hit must avoid duplicate upsert")
	assert.Empty(t, repo.subjectUpserts)

	// Callers with neither email nor account UUID keep using the subject-keyed row so saved settings stay intact.
	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{})
	require.Equal(t, "user-email-1", auth.UserIDFrom(ctx))
	require.Len(t, repo.subjectUpserts, 1)
	assert.Equal(t, "subj-1", repo.subjectUpserts[0].CredentialSubjectID)
}

func TestResolveUserIdentityFromContext_PersonalKeyWithoutProjectedEmailFallsBack(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-fallback"}}
	subjects := &fakeSubjectEmailLookup{emails: map[string]string{}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(8, 5*time.Minute),
		frozenClock(),
	).WithCredentialSubjectLookup(subjects)
	inst := &auth.Installation{ID: "inst-1"}
	key := &auth.APIKey{ID: "key-1", CredentialSubjectID: "subj-missing"}

	ctx := auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{
		AccountID: "00000000-0000-4000-8000-000000000042",
	})
	require.Equal(t, "user-fallback", auth.UserIDFrom(ctx))
	require.Len(t, repo.accountUpserts, 1)
	require.NotNil(t, repo.accountUpserts[0].CredentialSubjectID)
	assert.Equal(t, "subj-missing", *repo.accountUpserts[0].CredentialSubjectID)
	assert.Empty(t, repo.upserts)

	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{})
	require.Equal(t, "user-fallback", auth.UserIDFrom(ctx))
	require.Len(t, repo.subjectUpserts, 1)
	assert.Equal(t, "subj-missing", repo.subjectUpserts[0].CredentialSubjectID)
}

func TestResolveUserIdentityFromContext_PersonalKeyWithAccountUUIDUsesSeparateCacheKey(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(16, 5*time.Minute),
		frozenClock(),
	)
	inst := &auth.Installation{ID: "inst-1"}
	const accountID = "00000000-0000-4000-8000-000000000042"

	// First request arrives on a shared/team key (no credential subject).
	teamKey := &auth.APIKey{ID: "key-team"}
	ctx := auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, teamKey, auth.Caller{AccountID: accountID})
	require.Equal(t, "user-1", auth.UserIDFrom(ctx))
	require.Len(t, repo.accountUpserts, 1)
	assert.Nil(t, repo.accountUpserts[0].CredentialSubjectID)

	// Second request arrives on a personal key with the same account UUID and no email.
	// Must not hit the subject-less account cache entry so credential_subject_id is attached.
	personalKey := &auth.APIKey{ID: "key-personal", CredentialSubjectID: "subj-1"}
	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, personalKey, auth.Caller{AccountID: accountID})
	require.Equal(t, "user-1", auth.UserIDFrom(ctx))
	require.Len(t, repo.accountUpserts, 2)
	require.NotNil(t, repo.accountUpserts[1].CredentialSubjectID)
	assert.Equal(t, "subj-1", *repo.accountUpserts[1].CredentialSubjectID)

	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, personalKey, auth.Caller{AccountID: accountID})
	require.Equal(t, "user-1", auth.UserIDFrom(ctx))
	assert.Len(t, repo.accountUpserts, 2, "repeat personal-key request must hit cache")

	// A different personal key with the same account UUID must not collide in cache.
	otherPersonalKey := &auth.APIKey{ID: "key-personal-2", CredentialSubjectID: "subj-2"}
	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, otherPersonalKey, auth.Caller{AccountID: accountID})
	require.Equal(t, "user-1", auth.UserIDFrom(ctx))
	require.Len(t, repo.accountUpserts, 3)
	require.NotNil(t, repo.accountUpserts[2].CredentialSubjectID)
	assert.Equal(t, "subj-2", *repo.accountUpserts[2].CredentialSubjectID)
}

func TestResolveUserIdentityFromContext_AccountSubjectCacheKeySeparatesFields(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-1"}}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(16, 5*time.Minute),
		frozenClock(),
	)
	inst := &auth.Installation{ID: "inst-1"}

	auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, &auth.APIKey{ID: "k1", CredentialSubjectID: "bc"}, auth.Caller{AccountID: "a"})
	auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, &auth.APIKey{ID: "k2", CredentialSubjectID: "c"}, auth.Caller{AccountID: "ab"})

	assert.Len(t, repo.accountUpserts, 2, "account_uuid and credential_subject_id must not concatenate into the same cache key")
}

func TestResolveUserIdentityFromContext_PersonalKeyEmailLookupErrorFallsBackWithoutCaching(t *testing.T) {
	repo := &fakeUserRepo{user: &auth.User{ID: "user-fallback"}}
	subjects := &fakeSubjectEmailLookup{err: errors.New("db down")}
	svc := auth.NewService(
		&fakeInstallationRepository{},
		&fakeAPIKeyRepository{byHash: map[string]fakeKeyRow{}},
		nil,
		repo,
		auth.NoOpAPIKeyCache{},
		auth.NewLRUUserCache(8, 5*time.Minute),
		frozenClock(),
	).WithCredentialSubjectLookup(subjects)
	inst := &auth.Installation{ID: "inst-1"}
	key := &auth.APIKey{ID: "key-1", CredentialSubjectID: "subj-1"}

	ctx := auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{
		AccountID: "00000000-0000-4000-8000-000000000042",
	})
	require.Equal(t, "user-fallback", auth.UserIDFrom(ctx))
	require.Len(t, repo.accountUpserts, 1)
	assert.Empty(t, repo.upserts)

	// Lookup error must not be cached: a subsequent call retries GetEmailForSubject.
	ctx = auth.ResolveUserIdentityFromContext(context.Background(), svc, inst, key, auth.Caller{
		AccountID: "00000000-0000-4000-8000-000000000043",
	})
	require.Equal(t, "user-fallback", auth.UserIDFrom(ctx))
	assert.Equal(t, 2, subjects.calls)
}

func TestSharedKeyBindingRequiresResolvedUserAndMatchingKey(t *testing.T) {
	svc := makeServiceWithUsers(t, &fakeUserRepo{user: &auth.User{ID: "pool-user"}})
	for range 2 {
		ctx := svc.ResolveAndStashUnidentifiedKeyUser(t.Context(), "installation", "shared")
		require.True(t, auth.IsUnidentifiedKeyUser(ctx, "shared"))
		require.False(t, auth.IsUnidentifiedKeyUser(ctx, "different"))
		require.False(t, auth.IsUnidentifiedKeyUser(context.WithValue(ctx, auth.UserIDContextKey{}, "member"), "shared"))
	}
	failed := makeServiceWithUsers(t, &fakeUserRepo{err: errors.New("failed")})
	require.False(t, auth.IsUnidentifiedKeyUser(failed.ResolveAndStashUnidentifiedKeyUser(t.Context(), "installation", "shared"), "shared"))
}
