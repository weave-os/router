package oidcjwks_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/oidcjwks"
)

type issuerServer struct {
	server        *httptest.Server
	keys          atomic.Pointer[jose.JSONWebKeySet]
	rawKeys       atomic.Pointer[[]byte]
	jwksHits      atomic.Int32
	discoveryHits atomic.Int32
	failing       atomic.Bool
	issuerName    string
}

func newIssuerServer(t *testing.T) *issuerServer {
	t.Helper()
	s := &issuerServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		s.discoveryHits.Add(1)
		if s.failing.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		issuer := s.issuerName
		if issuer == "" {
			issuer = s.server.URL
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": s.server.URL + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		s.jwksHits.Add(1)
		if raw := s.rawKeys.Load(); raw != nil {
			_, _ = w.Write(*raw)
			return
		}
		_ = json.NewEncoder(w).Encode(s.keys.Load())
	})
	s.server = httptest.NewTLSServer(mux)
	t.Cleanup(s.server.Close)
	return s
}

// publishRaw serves an arbitrary JWKS document, so a test can include members
// that go-jose cannot decode next to usable signing keys.
func (s *issuerServer) publishRaw(t *testing.T, document string) {
	t.Helper()
	raw := []byte(document)
	s.rawKeys.Store(&raw)
}

// rsaJWKMember renders a public RSA signing key as a JWKS member object.
func rsaJWKMember(t *testing.T, key *rsa.PublicKey, kid string) map[string]any {
	t.Helper()
	return map[string]any{
		"kty": "RSA",
		"use": "sig",
		"kid": kid,
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
	}
}

func jwksDocument(members ...map[string]any) string {
	encoded, _ := json.Marshal(map[string]any{"keys": members})
	return string(encoded)
}

func x25519EncryptionJWKMember(t *testing.T, kid string) map[string]any {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	return map[string]any{
		"kty": "OKP",
		"crv": "X25519",
		"use": "enc",
		"kid": kid,
		"x":   base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
	}
}

func (s *issuerServer) publish(t *testing.T, kid string) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	s.keys.Store(&jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"}}})
	return key
}

func TestKeySetResolvesKeysThroughDiscovery(t *testing.T) {
	issuer := newIssuerServer(t)
	signing := issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)
	assert.Equal(t, &signing.PublicKey, got)

	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)
	assert.Equal(t, int32(1), issuer.jwksHits.Load(), "a cached set serves repeat lookups")
}

func TestKeySetRefetchesOnRotationButRateLimitsUnknownKids(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)

	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "unknown")
	require.ErrorIs(t, err, auth.ErrInvalidToken)
	assert.Equal(t, int32(1), issuer.jwksHits.Load(), "unknown kids inside the refresh interval do not hit the issuer")

	rotated := issuer.publish(t, "k2")
	now = now.Add(2 * time.Minute)
	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k2")
	require.NoError(t, err)
	assert.Equal(t, &rotated.PublicKey, got)
	assert.Equal(t, int32(2), issuer.jwksHits.Load())
}

func TestKeySetRejectsAMismatchedDiscoveryIssuer(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	issuer.issuerName = "https://someone-else.example"
	keys := oidcjwks.New(issuer.server.Client(), nil)

	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.ErrorIs(t, err, oidcjwks.ErrFetch)
	assert.Zero(t, issuer.jwksHits.Load())
}

func TestKeySetServesLastGoodKeysWhileTheIssuerIsUnreachable(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)

	issuer.failing.Store(true)
	now = now.Add(oidcjwks.DefaultTTL + time.Second)
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err, "a refresh outage must not reject a key that was last served by the issuer")
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err, "the last-good key keeps working while refreshes are backing off")
	assert.Equal(t, int32(2), issuer.discoveryHits.Load(), "backoff still rate limits refreshes during the outage")

	now = now.Add(2 * time.Minute)
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "unknown")
	require.ErrorIs(t, err, oidcjwks.ErrFetch, "a key the issuer never served must not be trusted during an outage")

	issuer.failing.Store(false)
	rotated := issuer.publish(t, "k2")
	now = now.Add(2 * time.Minute)
	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k2")
	require.NoError(t, err, "traffic recovers once the issuer is reachable again")
	assert.Equal(t, &rotated.PublicKey, got)
}

func TestKeySetFailsClosedWhenLastGoodKeysOutliveTheGrace(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)

	issuer.failing.Store(true)
	now = now.Add(oidcjwks.StaleKeyGrace)
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.ErrorIs(t, err, oidcjwks.ErrFetch, "keys older than the grace must not be trusted while the issuer is unreachable")
}

func TestKeySetDropsLastGoodKeysWhenDiscoveryNamesAnotherIssuer(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)

	issuer.issuerName = "https://someone-else.example"
	now = now.Add(oidcjwks.DefaultTTL + time.Second)
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.ErrorIs(t, err, oidcjwks.ErrFetch, "a discovery document naming another issuer is not an outage")
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.ErrorIs(t, err, oidcjwks.ErrFetch, "the refusal holds while refreshes are backing off")
}

func TestKeySetBacksOffAfterAFailedRefresh(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	issuer.failing.Store(true)
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

	for range 3 {
		_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
		require.ErrorIs(t, err, oidcjwks.ErrFetch)
	}
	assert.Equal(t, int32(1), issuer.discoveryHits.Load(), "failed fetches are rate limited like unknown kids")

	issuer.failing.Store(false)
	now = now.Add(2 * time.Minute)
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)
}

// RFC 7517 §5: a JWKS member the router does not understand must be ignored,
// not fail the set. go-jose rejects the whole document when any single member
// cannot be decoded, which used to refuse every token from the issuer.
func TestKeySetIgnoresUnparsableMembersNextToUsableKeys(t *testing.T) {
	issuer := newIssuerServer(t)
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	issuer.publishRaw(t, jwksDocument(
		rsaJWKMember(t, &signing.PublicKey, "sig-1"),
		x25519EncryptionJWKMember(t, "enc-1"),
	))
	keys := oidcjwks.New(issuer.server.Client(), nil)

	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
	require.NoError(t, err, "an unparsable sibling must not reject a usable signing key")
	assert.Equal(t, &signing.PublicKey, got)
}

// A member that is not even a JSON object is skipped like any other unparsable
// member instead of failing the decode.
func TestKeySetIgnoresNonObjectMembers(t *testing.T) {
	issuer := newIssuerServer(t)
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	member, err := json.Marshal(rsaJWKMember(t, &signing.PublicKey, "sig-1"))
	require.NoError(t, err)
	issuer.publishRaw(t, `{"keys":[`+string(member)+`,"not-an-object"]}`)
	keys := oidcjwks.New(issuer.server.Client(), nil)

	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
	require.NoError(t, err)
	assert.Equal(t, &signing.PublicKey, got)
}

// A document that parses but yields no usable key at all is not a successful
// fetch. Treating it as one would replace the cached set with an empty map and
// reject every token with a key the router had already resolved.
func TestKeySetKeepsLastGoodKeysWhenNoMemberIsUsable(t *testing.T) {
	issuer := newIssuerServer(t)
	signing := issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)
	require.Equal(t, &signing.PublicKey, got)

	issuer.publishRaw(t, `{"keys":[{"kty":"WEIRD","kid":"x"},"not-an-object"]}`)
	now = now.Add(oidcjwks.DefaultTTL + time.Second)

	got, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err, "a refresh that parses to no usable key must not drop last-good keys")
	assert.Equal(t, &signing.PublicKey, got)

	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "unknown")
	require.Error(t, err, "a key the issuer never served is still refused")
}
