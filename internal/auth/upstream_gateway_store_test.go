package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/auth"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeGatewayIssuerStore struct {
	mu                       sync.Mutex
	records                  map[string]auth.UpstreamGatewayIssuerRecord
	retiredSessionIssuerKIDs map[string]time.Time
	clock                    *time.Time
	failing                  error
	failAfterOK              bool
	lists                    int
}

func newFakeGatewayIssuerStore() *fakeGatewayIssuerStore {
	now := sessionClock
	return &fakeGatewayIssuerStore{records: map[string]auth.UpstreamGatewayIssuerRecord{}, retiredSessionIssuerKIDs: map[string]time.Time{}, clock: &now}
}

func (s *fakeGatewayIssuerStore) ListUpstreamGatewayIssuers(context.Context) ([]auth.UpstreamGatewayIssuerRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lists++
	if s.failing != nil {
		return nil, s.failing
	}
	out := make([]auth.UpstreamGatewayIssuerRecord, 0, len(s.records))
	for _, record := range s.records {
		out = append(out, record)
	}
	return out, nil
}

func (s *fakeGatewayIssuerStore) UpsertUpstreamGatewayIssuer(_ context.Context, record auth.UpstreamGatewayIssuerRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, exists := s.records[record.Issuer]
	record.PublicKeys = previous.PublicKeys
	record.RetiredSessionIssuerKIDs = previous.RetiredSessionIssuerKIDs
	if exists && previous.SessionIssuerKID != record.SessionIssuerKID {
		record.RetiredSessionIssuerKIDs = append(record.RetiredSessionIssuerKIDs, previous.SessionIssuerKID)
	}
	s.records[record.Issuer] = record
	return nil
}

func (s *fakeGatewayIssuerStore) DisableUpstreamGatewayIssuer(_ context.Context, issuer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[issuer]
	if !ok {
		return auth.ErrUpstreamGatewayIssuerNotFound
	}
	record.Disabled = true
	s.records[issuer] = record
	return nil
}

func (s *fakeGatewayIssuerStore) DeleteUpstreamGatewayIssuer(_ context.Context, issuer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[issuer]
	if !ok {
		return auth.ErrUpstreamGatewayIssuerNotFound
	}
	delete(s.records, issuer)
	for _, kid := range append(record.RetiredSessionIssuerKIDs, record.SessionIssuerKID) {
		s.retiredSessionIssuerKIDs[kid] = *s.clock
	}
	return nil
}

func (s *fakeGatewayIssuerStore) ListRetiredUpstreamGatewaySessionIssuerKIDs(_ context.Context, retiredAfter time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failing != nil {
		return nil, s.failing
	}
	var kids []string
	for kid, retiredAt := range s.retiredSessionIssuerKIDs {
		if retiredAt.After(retiredAfter) {
			kids = append(kids, kid)
		}
	}
	return kids, nil
}

func (s *fakeGatewayIssuerStore) AddUpstreamGatewayPublicKey(_ context.Context, issuer string, key auth.UpstreamGatewayPublicKeyRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[issuer]
	if !ok {
		return auth.ErrUpstreamGatewayIssuerNotFound
	}
	record.PublicKeys = append(record.PublicKeys, key)
	s.records[issuer] = record
	return nil
}

func (s *fakeGatewayIssuerStore) RevokeUpstreamGatewayPublicKey(_ context.Context, issuer, kid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failAfterOK {
		s.failing = errors.New("database unavailable")
	}
	record := s.records[issuer]
	for n, key := range record.PublicKeys {
		if key.KID == kid {
			record.PublicKeys = append(record.PublicKeys[:n], record.PublicKeys[n+1:]...)
			s.records[issuer] = record
			return nil
		}
	}
	return auth.ErrUpstreamGatewayPublicKeyNotFound
}

type storeGatewayFixture struct {
	staticGatewayFixture
	store *fakeGatewayIssuerStore
	clock *time.Time
	svc   *auth.Service
}

func newStoreGatewayFixture(t *testing.T, static []auth.UpstreamGatewayIssuer) storeGatewayFixture {
	t.Helper()
	f := storeGatewayFixture{staticGatewayFixture: newStaticGatewayFixture(t), store: newFakeGatewayIssuerStore()}
	now := sessionClock
	f.clock = &now
	f.store.clock = f.clock
	f.svc = f.service(t, static, nil).WithUpstreamGatewayIssuerStore(f.store, func() time.Time { return *f.clock })
	return f
}

func (f storeGatewayFixture) issuerRecord() auth.UpstreamGatewayIssuerRecord {
	return auth.UpstreamGatewayIssuerRecord{
		Issuer:           staticGatewayIssuer,
		Audience:         staticGatewayAudience,
		Subjects:         []string{staticGatewayIssuer},
		Algorithms:       []string{"RS256"},
		MaxLifetime:      5 * time.Minute,
		Leeway:           time.Minute,
		SessionIssuerKID: f.issuer.kid,
	}
}

func (f storeGatewayFixture) token(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	return signStatic(t, jwt.SigningMethodRS256, key, keyFingerprint(t, &key.PublicKey, base64.RawURLEncoding), f.claims())
}

func (f storeGatewayFixture) verify(t *testing.T, token string) error {
	t.Helper()
	_, _, _, _, _, err := f.svc.VerifyUpstreamGatewayToken(context.Background(), token)
	return err
}

func TestUpstreamGatewayIssuerStore_AddsAndRotatesKeysWithoutRestart(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.ErrorIs(t, f.verify(t, f.token(t, f.signing)), auth.ErrInvalidToken)

	require.NoError(t, f.svc.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	kid, err := f.svc.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, publicKeyPEM(t, &f.signing.PublicKey))
	require.NoError(t, err)
	assert.Equal(t, keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding), kid, "kid is the SHA-256 DER fingerprint")
	require.NoError(t, f.verify(t, f.token(t, f.signing)), "a write on this replica is visible immediately")

	_, err = f.svc.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, publicKeyPEM(t, &f.rotated.PublicKey))
	require.NoError(t, err)
	require.NoError(t, f.verify(t, f.token(t, f.rotated)), "both keys verify during rotation")
	require.NoError(t, f.svc.RevokeUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, kid))
	err = f.verify(t, f.token(t, f.signing))
	require.ErrorIs(t, err, auth.ErrInvalidToken)
	require.NoError(t, f.verify(t, f.token(t, f.rotated)))
}

func TestUpstreamGatewayIssuerStore_OtherReplicasRefreshWithinTTL(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.ErrorIs(t, f.verify(t, f.token(t, f.signing)), auth.ErrInvalidToken)

	require.NoError(t, f.store.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	require.NoError(t, f.store.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, auth.UpstreamGatewayPublicKeyRecord{
		KID: keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding), PEM: publicKeyPEM(t, &f.signing.PublicKey),
	}))
	*f.clock = f.clock.Add(time.Minute - time.Second)
	require.ErrorIs(t, f.verify(t, f.token(t, f.signing)), auth.ErrInvalidToken, "the cached snapshot is still fresh")
	*f.clock = f.clock.Add(time.Second)
	require.NoError(t, f.verify(t, f.token(t, f.signing)), "replicas pick up a change within a minute")
}

func TestUpstreamGatewayIssuerStore_StoredIssuerReplacesStaticEntry(t *testing.T) {
	f := newStaticGatewayFixture(t)
	static, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	sf := newStoreGatewayFixture(t, static)
	sf.staticGatewayFixture = f
	sf.svc = f.service(t, static, nil).WithUpstreamGatewayIssuerStore(sf.store, func() time.Time { return *sf.clock })
	ctx := context.Background()
	require.NoError(t, sf.verify(t, sf.token(t, f.signing)), "static entry keeps working until the store names the issuer")

	require.NoError(t, sf.svc.UpsertUpstreamGatewayIssuer(ctx, sf.issuerRecord()))
	err = sf.verify(t, sf.token(t, f.signing))
	require.ErrorIs(t, err, auth.ErrInvalidToken, "a stored issuer without keys rejects instead of falling back")

	_, err = sf.svc.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, publicKeyPEM(t, &f.rotated.PublicKey))
	require.NoError(t, err)
	require.NoError(t, sf.verify(t, sf.token(t, f.rotated)))
	require.ErrorIs(t, sf.verify(t, sf.token(t, f.signing)), auth.ErrInvalidToken, "static keys no longer apply")

	require.NoError(t, sf.svc.DisableUpstreamGatewayIssuer(ctx, staticGatewayIssuer))
	require.ErrorIs(t, sf.verify(t, sf.token(t, f.rotated)), auth.ErrInvalidToken, "a disabled issuer rejects every token")
}

func TestUpstreamGatewayIssuerStore_FailsClosed(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	f.store.failing = errors.New("database unavailable")
	err := f.verify(t, f.token(t, f.signing))
	require.ErrorIs(t, err, auth.ErrUpstreamGatewayIssuersUnavailable)
	require.NotErrorIs(t, err, auth.ErrInvalidToken, "an unreadable store is an outage, not a bad credential")

	f.store.failing = nil
	*f.clock = f.clock.Add(time.Minute)
	require.NoError(t, f.store.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	require.NoError(t, f.store.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, auth.UpstreamGatewayPublicKeyRecord{
		KID: keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding), PEM: publicKeyPEM(t, &f.signing.PublicKey),
	}))
	require.NoError(t, f.verify(t, f.token(t, f.signing)))

	f.store.failing = errors.New("database unavailable")
	*f.clock = f.clock.Add(auth.UpstreamGatewayIssuerCacheTTL)
	require.NoError(t, f.verify(t, f.token(t, f.signing)), "a recent snapshot survives a failed refresh")
	*f.clock = f.clock.Add(auth.UpstreamGatewayIssuerMaxStaleness)
	require.ErrorIs(t, f.verify(t, f.token(t, f.signing)), auth.ErrUpstreamGatewayIssuersUnavailable)
}

func TestAddUpstreamGatewayPublicKey_Validation(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.NoError(t, f.svc.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: mustPKCS8(t, f.signing)}))
	cases := map[string]string{
		"private key":         private,
		"rsa private key":     string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(f.signing)})),
		"public then private": publicKeyPEM(t, &f.signing.PublicKey) + private,
		"rsa under 2048 bits": rsa1024PublicKeyPEM,
		"non-rsa key":         publicKeyPEM(t, &ec.PublicKey),
		"not pem":             "not a key",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, raw)
			require.ErrorIs(t, err, auth.ErrInvalidUpstreamGatewayIssuer)
			assert.NotContains(t, err.Error(), "PRIVATE KEY-----\n", "errors never echo key material")
		})
	}
	_, err = f.svc.AddUpstreamGatewayPublicKey(ctx, "missing-issuer", publicKeyPEM(t, &f.signing.PublicKey))
	require.ErrorIs(t, err, auth.ErrUpstreamGatewayIssuerNotFound)
}

func TestUpsertUpstreamGatewayIssuer_Validation(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	cases := map[string]func(*auth.UpstreamGatewayIssuerRecord){
		"empty issuer":           func(r *auth.UpstreamGatewayIssuerRecord) { r.Issuer = "" },
		"empty audience":         func(r *auth.UpstreamGatewayIssuerRecord) { r.Audience = "" },
		"no subjects":            func(r *auth.UpstreamGatewayIssuerRecord) { r.Subjects = nil },
		"symmetric algorithm":    func(r *auth.UpstreamGatewayIssuerRecord) { r.Algorithms = []string{"HS256"} },
		"non-rsa algorithm":      func(r *auth.UpstreamGatewayIssuerRecord) { r.Algorithms = []string{"ES256"} },
		"leeway above maximum":   func(r *auth.UpstreamGatewayIssuerRecord) { r.Leeway = auth.MaxUpstreamGatewayLeeway + time.Second },
		"no max lifetime":        func(r *auth.UpstreamGatewayIssuerRecord) { r.MaxLifetime = 0 },
		"missing session issuer": func(r *auth.UpstreamGatewayIssuerRecord) { r.SessionIssuerKID = "" },
		"unknown surface":        func(r *auth.UpstreamGatewayIssuerRecord) { r.Surfaces = []auth.UpstreamGatewaySurface{"embeddings"} },
		"bad session header":     func(r *auth.UpstreamGatewayIssuerRecord) { r.SessionHeaders = []string{"bad header"} },
		"unknown session issuer": func(r *auth.UpstreamGatewayIssuerRecord) { r.SessionIssuerKID = "unregistered-session-issuer" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			record := f.issuerRecord()
			mutate(&record)
			require.ErrorIs(t, f.svc.UpsertUpstreamGatewayIssuer(context.Background(), record), auth.ErrInvalidUpstreamGatewayIssuer)
		})
	}
}

func (f storeGatewayFixture) sessionPrincipal(t *testing.T) (*auth.UpstreamGatewayPrincipal, error) {
	t.Helper()
	ctx := context.Background()
	_, key, _, _, session, err := f.svc.VerifySessionToken(ctx, f.issuer.sign(t, f.issuer.claims(), nil), true)
	require.NoError(t, err)
	return f.svc.UpstreamGatewayForSessionToken(ctx, key, session)
}

func TestUpstreamGatewayForSessionToken_StaticBindingOnColdStore(t *testing.T) {
	f := newStaticGatewayFixture(t)
	static, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	sf := newStoreGatewayFixture(t, static)
	sf.staticGatewayFixture = f
	sf.svc = f.service(t, static, nil).WithUpstreamGatewayIssuerStore(sf.store, func() time.Time { return *sf.clock })

	principal, err := sf.sessionPrincipal(t)
	require.NoError(t, err)
	require.NotNil(t, principal, "a session request is the first one this replica serves; the env binding still applies")
	assert.Equal(t, staticGatewayIssuer, principal.Issuer)
}

func TestUpstreamGatewayForSessionToken_StoredBindings(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.NoError(t, f.store.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))

	principal, err := f.sessionPrincipal(t)
	require.NoError(t, err)
	require.NotNil(t, principal, "a cold cache loads the stored binding")
	assert.Equal(t, staticGatewayIssuer, principal.Issuer)

	require.NoError(t, f.svc.DisableUpstreamGatewayIssuer(ctx, staticGatewayIssuer))
	principal, err = f.sessionPrincipal(t)
	require.ErrorIs(t, err, auth.ErrInvalidToken, "a disabled gateway's sessions are rejected, not served as plain sessions")
	assert.Nil(t, principal)
}

func TestUpstreamGatewayForSessionToken_ActiveBindingOutranksRetiredGateway(t *testing.T) {
	f := newStaticGatewayFixture(t)
	static, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	sf := newStoreGatewayFixture(t, static)
	sf.staticGatewayFixture = f
	sf.svc = f.service(t, static, nil).WithUpstreamGatewayIssuerStore(sf.store, func() time.Time { return *sf.clock })
	ctx := context.Background()
	retired := sf.issuerRecord()
	retired.Issuer = "retired-gateway"
	retired.Subjects = []string{"retired-gateway"}
	require.NoError(t, sf.store.UpsertUpstreamGatewayIssuer(ctx, retired))
	require.NoError(t, sf.store.DisableUpstreamGatewayIssuer(ctx, retired.Issuer))

	principal, err := sf.sessionPrincipal(t)
	require.NoError(t, err)
	require.NotNil(t, principal, "the env gateway that took over the session key keeps its sessions")
	assert.Equal(t, staticGatewayIssuer, principal.Issuer)
}

func TestUpsertUpstreamGatewayIssuer_CannotShadowAnOIDCIssuer(t *testing.T) {
	f := newGatewayFixture(t)
	svc := f.service(t).WithUpstreamGatewayIssuerStore(newFakeGatewayIssuerStore(), nil)
	err := svc.UpsertUpstreamGatewayIssuer(context.Background(), auth.UpstreamGatewayIssuerRecord{
		Issuer: gatewayIssuerURL, Audience: gatewayAudience, Subjects: []string{gatewaySubject}, Algorithms: []string{"RS256"},
		MaxLifetime: 5 * time.Minute, Leeway: time.Minute, SessionIssuerKID: f.issuer.kid,
	})
	require.ErrorIs(t, err, auth.ErrInvalidUpstreamGatewayIssuer, "uploaded keys never replace an identity provider's discovered keys")
}

func TestUpstreamGatewayIssuerStore_RejectsWritesForAnOIDCIssuer(t *testing.T) {
	f := newGatewayFixture(t)
	svc := f.service(t).WithUpstreamGatewayIssuerStore(newFakeGatewayIssuerStore(), nil)
	ctx := context.Background()
	require.ErrorIs(t, svc.DisableUpstreamGatewayIssuer(ctx, gatewayIssuerURL), auth.ErrInvalidUpstreamGatewayIssuer, "a row cleanup never takes an env-managed OIDC issuer offline")
	_, err := svc.AddUpstreamGatewayPublicKey(ctx, " "+gatewayIssuerURL+" ", publicKeyPEM(t, &f.signing.PublicKey))
	require.ErrorIs(t, err, auth.ErrInvalidUpstreamGatewayIssuer, "uploaded keys never apply to an identity provider's discovered keys")
	require.ErrorIs(t, svc.RevokeUpstreamGatewayPublicKey(ctx, gatewayIssuerURL, "SHA256:any"), auth.ErrInvalidUpstreamGatewayIssuer, "a revoke that cannot stop a discovered key is refused, not reported as done")
}

func TestDeleteUpstreamGatewayIssuer_ClearsAStoredRowWithoutTouchingTheOIDCIssuer(t *testing.T) {
	f := newGatewayFixture(t)
	store := newFakeGatewayIssuerStore()
	store.records[gatewayIssuerURL] = auth.UpstreamGatewayIssuerRecord{
		Issuer: gatewayIssuerURL, Audience: gatewayAudience, Subjects: []string{gatewaySubject}, Algorithms: []string{"RS256"},
		MaxLifetime: 5 * time.Minute, Leeway: time.Minute, SessionIssuerKID: "stale-session-kid", Disabled: true,
		PublicKeys: []auth.UpstreamGatewayPublicKeyRecord{{KID: "SHA256:stale", PEM: publicKeyPEM(t, &f.signing.PublicKey)}},
	}
	svc := f.service(t).WithUpstreamGatewayIssuerStore(store, nil)
	ctx := context.Background()
	_, _, _, _, _, err := svc.VerifyUpstreamGatewayToken(ctx, f.sign(t, f.claims(), nil))
	require.ErrorIs(t, err, auth.ErrInvalidToken, "a disabled stored row still cuts the issuer off")

	require.NoError(t, svc.DeleteUpstreamGatewayIssuer(ctx, " "+gatewayIssuerURL+" "), "a stored row env shadows over OIDC can still be removed")
	assert.Empty(t, store.records, "the row and its uploaded keys are gone, so they cannot come back if env stops serving the name")
	_, _, _, _, principal, err := svc.VerifyUpstreamGatewayToken(ctx, f.sign(t, f.claims(), nil))
	require.NoError(t, err, "the env OIDC issuer serves again")
	assert.Equal(t, gatewayIssuerURL, principal.Issuer)
	require.ErrorIs(t, svc.DeleteUpstreamGatewayIssuer(ctx, gatewayIssuerURL), auth.ErrUpstreamGatewayIssuerNotFound)
}

func TestDeleteUpstreamGatewayIssuer_KeepsRejectingItsSessions(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.NoError(t, f.store.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	principal, err := f.sessionPrincipal(t)
	require.NoError(t, err)
	require.NotNil(t, principal)

	require.NoError(t, f.svc.DeleteUpstreamGatewayIssuer(ctx, staticGatewayIssuer))
	principal, err = f.sessionPrincipal(t)
	require.ErrorIs(t, err, auth.ErrInvalidToken, "a deleted gateway's sessions are rejected, not served as plain sessions")
	assert.Nil(t, principal)
}

func TestDeleteUpstreamGatewayIssuer_StopsRejectingItsSessionIssuerOnceItsSessionsExpire(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.NoError(t, f.store.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	require.NoError(t, f.svc.DeleteUpstreamGatewayIssuer(ctx, staticGatewayIssuer))

	deletedAt := *f.clock
	*f.clock = deletedAt.Add(auth.SessionTokenMaxLifetime + auth.SessionTokenLeeway + time.Second)
	_, err := f.sessionPrincipal(t)
	require.ErrorIs(t, err, auth.ErrInvalidToken, "a session issued up to the leeway in the future can still be valid")

	*f.clock = deletedAt.Add(auth.SessionTokenMaxLifetime + auth.SessionTokenLeeway + auth.UpstreamGatewayIssuerCacheTTL + time.Second)
	principal, err := f.sessionPrincipal(t)
	require.NoError(t, err, "no session bound to the deleted gateway can still be valid, so its session issuer serves plain sessions again")
	assert.Nil(t, principal)
}

func TestDeleteUpstreamGatewayIssuer_RefusesToRestoreAConflictingSessionBinding(t *testing.T) {
	f := newStaticGatewayFixture(t)
	static, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	sf := newStoreGatewayFixture(t, static)
	sf.staticGatewayFixture = f
	sf.svc = f.service(t, static, nil).WithUpstreamGatewayIssuerStore(sf.store, func() time.Time { return *sf.clock })
	ctx := context.Background()
	override := sf.issuerRecord()
	override.SessionIssuerKID = "override-session-kid"
	require.NoError(t, sf.store.UpsertUpstreamGatewayIssuer(ctx, override))
	second := sf.issuerRecord()
	second.Issuer = "second-gateway"
	second.Subjects = []string{"second-gateway"}
	require.NoError(t, sf.store.UpsertUpstreamGatewayIssuer(ctx, second))

	require.ErrorIs(t, sf.svc.DeleteUpstreamGatewayIssuer(ctx, staticGatewayIssuer), auth.ErrInvalidUpstreamGatewayIssuer,
		"the env entry it would restore binds a session issuer another gateway already holds")
	assert.Contains(t, sf.store.records, staticGatewayIssuer)
}

func TestUpstreamGatewayForSessionToken_FailsClosed(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	f.store.failing = errors.New("database unavailable")
	principal, err := f.sessionPrincipal(t)
	require.ErrorIs(t, err, auth.ErrUpstreamGatewayIssuersUnavailable)
	assert.Nil(t, principal)
}

func TestUpstreamGatewayIssuerStore_FailedReloadAfterWriteFailsClosed(t *testing.T) {
	f := newStoreGatewayFixture(t, nil)
	ctx := context.Background()
	require.NoError(t, f.svc.UpsertUpstreamGatewayIssuer(ctx, f.issuerRecord()))
	kid, err := f.svc.AddUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, publicKeyPEM(t, &f.signing.PublicKey))
	require.NoError(t, err)
	require.NoError(t, f.verify(t, f.token(t, f.signing)))

	f.store.failAfterOK = true
	require.ErrorIs(t, f.svc.RevokeUpstreamGatewayPublicKey(ctx, staticGatewayIssuer, kid), auth.ErrUpstreamGatewayIssuersUnavailable)
	require.ErrorIs(t, f.verify(t, f.token(t, f.signing)), auth.ErrUpstreamGatewayIssuersUnavailable, "a revoked key is never served from the pre-write snapshot")
}

func mustPKCS8(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return der
}

const rsa1024PublicKeyPEM = `-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQC7mC3dfP+oK5rAbV4P3cgL3vee
hXkXhutBii9uwRWeVa6+1cFakcgv1ZdaNQ29b4onZOzPC6J1z6uFFjm5UmRU8LUl
YvKpW9WJz9O2+nSoZ4gLaz+OMFfk6pt6K4iis/tswpMH0ogCboqndZUiVxHWA+m1
rsZxmWpsfqBoaTe5XwIDAQAB
-----END PUBLIC KEY-----
`
