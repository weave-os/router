package oidcjwks_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	server *httptest.Server
	jwks   atomic.Pointer[string]
}

func newRawIssuerServer(t *testing.T) *rawIssuerServer {
	t.Helper()
	s := &rawIssuerServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": s.server.URL, "jwks_uri": s.server.URL + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(*s.jwks.Load()))
	})
	s.server = httptest.NewTLSServer(mux)
	t.Cleanup(s.server.Close)
	return s
}

func (s *rawIssuerServer) publish(t *testing.T, members ...string) {
	t.Helper()
	body := `{"keys":[` + strings.Join(members, ",") + `]}`
	s.jwks.Store(&body)
}

func rsaSigningJWK(t *testing.T, kid string) (string, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	raw, err := json.Marshal(jose.JSONWebKey{Key: &key.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"})
	require.NoError(t, err)
	return string(raw), key
}

var unsupportedMembers = map[string]string{
	// X25519: an encryption key published next to the signing keys.
	"enc-1": `{"kty":"OKP","crv":"X25519","use":"enc","kid":"enc-1","x":"hSDwCYkwp1R0i33ctD73Wg2_Og0mOBr066SpjqqbTmo"}`,
	// ML-DSA / AKP: a newer kty the pinned go-jose does not know.
	"pq-1": `{"kty":"AKP","alg":"ML-DSA-44","kid":"pq-1","pub":"AAECAwQFBgcICQoLDA0ODw"}`,
	// secp256k1 EC: a curve go-jose does not support.
	"k1": `{"kty":"EC","crv":"secp256k1","kid":"k1","x":"AAAA","y":"AAAA"}`,
	// RSA without n: malformed member.
	"broken-1": `{"kty":"RSA","kid":"broken-1","e":"AQAB"}`,
}

func TestKeySetIgnoresMembersItCannotParse(t *testing.T) {
	issuer := newRawIssuerServer(t)
	signingJWK, signing := rsaSigningJWK(t, "sig-1")
	members := []string{signingJWK}
	for _, member := range unsupportedMembers {
		members = append(members, member)
	}
	issuer.publish(t, members...)

	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
	require.NoError(t, err, "an unsupported member must not fail the whole set")
	assert.True(t, signing.PublicKey.Equal(got))

	// A member that could not be parsed must never serve as a verification key.
	for kid := range unsupportedMembers {
		_, err := keys.VerificationKey(context.Background(), issuer.server.URL, kid)
		require.ErrorIs(t, err, auth.ErrInvalidToken, "kid %q must not resolve to a key", kid)
	}
}

// Each unsupported member on its own must not break the sibling signing key,
// so the tolerance does not depend on which one appears first.
func TestKeySetIgnoresEachUnsupportedMemberAlone(t *testing.T) {
	for kid, member := range unsupportedMembers {
		t.Run(kid, func(t *testing.T) {
			issuer := newRawIssuerServer(t)
			signingJWK, signing := rsaSigningJWK(t, "sig-1")
			issuer.publish(t, signingJWK, member)

			now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
			keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

			got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
			require.NoError(t, err, "member %q", kid)
			assert.True(t, signing.PublicKey.Equal(got))
		})
	}
}

// A set with no usable key must still fail closed for that kid.
func TestKeySetWithOnlyUnsupportedMembersFailsClosed(t *testing.T) {
	issuer := newRawIssuerServer(t)
	members := make([]string, 0, len(unsupportedMembers))
	for _, member := range unsupportedMembers {
		members = append(members, member)
	}
	issuer.publish(t, members...)

	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })

	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "sig-1")
	require.ErrorIs(t, err, auth.ErrInvalidToken)
}
