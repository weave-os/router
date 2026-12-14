package oidcjwks_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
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

// rawIssuerServer publishes a JWKS as raw JSON so a test can include members
// go-jose refuses to decode (an X25519 OKP key, an ML-DSA AKP key, a secp256k1
// EC key, an RSA key missing n). RFC 7517 §5 says a set member a consumer does
// not understand must be ignored, not treated as a broken set.
type rawIssuerServer struct {
	server   *httptest.Server
	jwks     atomic.Pointer[string]
	jwksHits atomic.Int32
}

func newRawIssuerServer(t *testing.T) *rawIssuerServer {
	t.Helper()
	s := &rawIssuerServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": s.server.URL, "jwks_uri": s.server.URL + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		s.jwksHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(*s.jwks.Load()))
	})
	s.server = httptest.NewTLSServer(mux)
	t.Cleanup(s.server.Close)
	return s
}

func (s *rawIssuerServer) publish(t *testing.T, members ...string) {
	t.Helper()
	body := `{"keys":[` + joinMembers(members) + `]}`
	s.jwks.Store(&body)
}

func joinMembers(members []string) string {
	out := ""
	for i, m := range members {
		if i > 0 {
			out += ","
		}
		out += m
	}
	return out
}

func rsaSigningJWK(t *testing.T, kid string) (string, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	raw, err := json.Marshal(jose.JSONWebKey{Key: &key.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"})
	require.NoError(t, err)
	return string(raw), key
}

var unsupportedMembers = []string{
	// X25519: an encryption key published next to the signing keys.
	`{"kty":"OKP","crv":"X25519","use":"enc","kid":"enc-1","x":"hSDwCYkwp1R0i33ctD73Wg2_Og0mOBr066SpjqqbTmo"}`,
	// ML-DSA / AKP: a newer kty the pinned go-jose does not know.
	`{"kty":"AKP","alg":"ML-DSA-44","kid":"pq-1","pub":"AAECAwQFBgcICQoLDA0ODw"}`,
	// secp256k1 EC: a curve go-jose does not support.
	`{"kty":"EC","crv":"secp256k1","kid":"k1","x":"AAAA","y":"AAAA"}`,
	// RSA without n: malformed member.
	`{"kty":"RSA","kid":"broken-1","e":"AQAB"}`,
}

func TestKeySetIgnoresMembersItCannotParse(t *testing.T) {
	issuer := newRawIssuerServer(t)
	signingJWK, signing := rsaSigningJWK(t, "sig-1")
	issuer.publish(t, append([]string{signingJWK}, unsupportedMembers...)...)

	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
	require.NoError(t, err, "an unsupported member must not fail the whole set")
	assert.True(t, signing.PublicKey.Equal(got))
}

// Each unsupported member on its own must not break the sibling signing key,
// so the tolerance does not depend on which one appears first.
func TestKeySetIgnoresEachUnsupportedMemberAlone(t *testing.T) {
	for i, member := range unsupportedMembers {
		t.Run(string(rune('a'+i)), func(t *testing.T) {
			issuer := newRawIssuerServer(t)
			signingJWK, signing := rsaSigningJWK(t, "sig-1")
			issuer.publish(t, signingJWK, member)

			now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
			keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

			got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
			require.NoError(t, err, "member %d", i)
			assert.True(t, signing.PublicKey.Equal(got))
		})
	}
}

// A set with no usable key must still fail closed for that kid.
func TestKeySetWithOnlyUnsupportedMembersFailsClosed(t *testing.T) {
	issuer := newRawIssuerServer(t)
	issuer.publish(t, unsupportedMembers...)

	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
	require.Error(t, err)
	assert.ErrorIs(t, err, auth.ErrInvalidToken)
}
