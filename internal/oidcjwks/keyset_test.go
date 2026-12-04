package oidcjwks_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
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

type issuerServer struct {
	server        *httptest.Server
	keys          atomic.Pointer[jose.JSONWebKeySet]
	rawKeys       atomic.Pointer[string]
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
			_, _ = w.Write([]byte(*raw))
			return
		}
		_ = json.NewEncoder(w).Encode(s.keys.Load())
	})
	s.server = httptest.NewTLSServer(mux)
	t.Cleanup(s.server.Close)
	return s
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

func (s *issuerServer) publishK1Among(t *testing.T, before, after []string) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	signing, err := json.Marshal(jose.JSONWebKey{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"})
	require.NoError(t, err)
	members := append(append(append([]string{}, before...), string(signing)), after...)
	s.publishRaw(`{"keys":[` + strings.Join(members, ",") + `]}`)
	return key
}

func (s *issuerServer) publishRaw(raw string) {
	s.rawKeys.Store(&raw)
}

func mismatchedX5CMember(t *testing.T, kid string) string {
	t.Helper()
	member, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other"}, NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<32, 0)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &other.PublicKey, other)
	require.NoError(t, err)
	raw, err := json.Marshal(jose.JSONWebKey{Key: &member.PublicKey, KeyID: kid, Algorithm: "RS256", Use: "sig"})
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	fields["x5c"] = []string{base64.StdEncoding.EncodeToString(der)}
	out, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(out)
}

var unusableJWKSMembers = map[string]string{
	"X25519 encryption key": `{"kty":"OKP","crv":"X25519","use":"enc","kid":"enc-1","x":"hSDwCYkwp1R0i33ctD73Wg2_Og0mOBr066SpjqqbTmo"}`,
	"secp256k1 EC key":      `{"kty":"EC","crv":"secp256k1","kid":"ec-k1","x":"gi0g9DzM2SvjVV7iD_upIGHJz-0Ku9NHS4zDHuUwOZI","y":"YsDjnDiiZRsjMF9uodiWkmEbz28U5CJR3HSmWs9fJ1o"}`,
	"unknown key type":      `{"kty":"AKP","alg":"ML-DSA-44","kid":"pq-1","pub":"AAAA"}`,
	"RSA key missing n":     `{"kty":"RSA","kid":"rsa-no-n","e":"AQAB"}`,
	"non-object member":     `"not-a-key"`,
	"null member":           `null`,
}

func fixedClock() func() time.Time {
	return func() time.Time { return time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC) }
}

func TestKeySetSkipsJWKSMembersItCannotParse(t *testing.T) {
	for name, member := range unusableJWKSMembers {
		for _, position := range []string{"before", "after"} {
			t.Run(name+" "+position+" the signing key", func(t *testing.T) {
				issuer := newIssuerServer(t)
				var signing *rsa.PrivateKey
				if position == "before" {
					signing = issuer.publishK1Among(t, []string{member}, nil)
				} else {
					signing = issuer.publishK1Among(t, nil, []string{member})
				}
				keys := oidcjwks.New(issuer.server.Client(), fixedClock())

				got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
				require.NoError(t, err)
				assert.Equal(t, &signing.PublicKey, got)
			})
		}
	}
}

func TestKeySetRefusesAKidWhoseMemberCannotBeParsed(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publishK1Among(t, []string{unusableJWKSMembers["unknown key type"]}, nil)
	keys := oidcjwks.New(issuer.server.Client(), fixedClock())

	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "pq-1")
	require.ErrorIs(t, err, auth.ErrInvalidToken)
}

func TestKeySetNeverTrustsAnUnparsableDuplicateOfAValidKid(t *testing.T) {
	duplicates := map[string]string{
		"unknown key type with the same kid": `{"kty":"AKP","alg":"ML-DSA-44","kid":"k1","pub":"AAAA"}`,
		"x5c that does not match the key":    mismatchedX5CMember(t, "k1"),
	}
	for name, duplicate := range duplicates {
		for _, position := range []string{"before", "after"} {
			t.Run(name+" "+position+" the valid key", func(t *testing.T) {
				issuer := newIssuerServer(t)
				var signing *rsa.PrivateKey
				if position == "before" {
					signing = issuer.publishK1Among(t, []string{duplicate}, nil)
				} else {
					signing = issuer.publishK1Among(t, nil, []string{duplicate})
				}
				keys := oidcjwks.New(issuer.server.Client(), fixedClock())

				got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
				require.NoError(t, err)
				assert.Equal(t, &signing.PublicKey, got)
			})
		}
	}
}

func TestKeySetKeepsLastGoodKeysWhenNoJWKSMemberCanBeParsed(t *testing.T) {
	issuer := newIssuerServer(t)
	signing := issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)

	issuer.publishRaw(`{"keys":[` + unusableJWKSMembers["unknown key type"] + `,` + unusableJWKSMembers["null member"] + `]}`)
	now = now.Add(11 * time.Minute)
	got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err, "a JWKS with no parsable member is treated like an unreachable issuer")
	assert.Equal(t, &signing.PublicKey, got)

	now = now.Add(oidcjwks.StaleKeyGrace)
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.ErrorIs(t, err, oidcjwks.ErrFetch)
}

func rsaMember(t *testing.T, kid, use string) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	raw, err := json.Marshal(jose.JSONWebKey{Key: &key.PublicKey, KeyID: kid, Algorithm: "RS256", Use: use})
	require.NoError(t, err)
	return key, string(raw)
}

func republishedUnparsableK1(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"unknown key type":                `{"kty":"AKP","alg":"ML-DSA-44","kid":"k1","pub":"AAAA"}`,
		"x5c that does not match the key": mismatchedX5CMember(t, "k1"),
	}
}

func TestKeySetDropsALastGoodKeyTheIssuerRepublishesUnparsable(t *testing.T) {
	for name, k1 := range republishedUnparsableK1(t) {
		t.Run(name, func(t *testing.T) {
			issuer := newIssuerServer(t)
			issuer.publish(t, "k1")
			now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
			keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
			_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
			require.NoError(t, err)

			// The issuer now serves k1 in a form go-jose rejects next to a new key that
			// parses, so k1 is treated like a key the issuer withdrew.
			rotated, k2 := rsaMember(t, "k2", "sig")
			issuer.publishRaw(`{"keys":[` + k1 + `,` + k2 + `]}`)

			now = now.Add(oidcjwks.DefaultTTL + time.Second)
			_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
			require.ErrorIs(t, err, auth.ErrInvalidToken, "a key the issuer no longer publishes in a usable form is not trusted")
			got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k2")
			require.NoError(t, err, "the keys that do parse are served right away")
			assert.Equal(t, &rotated.PublicKey, got)
		})
	}
}

func TestKeySetKeepsLastGoodKeysWhenSkippingLeavesNoUsableKey(t *testing.T) {
	for name, k1 := range republishedUnparsableK1(t) {
		t.Run(name, func(t *testing.T) {
			issuer := newIssuerServer(t)
			original := issuer.publish(t, "k1")
			now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
			keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
			_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
			require.NoError(t, err)

			// Every other member parses but none can verify a token, so the document
			// is treated like an unreachable issuer rather than an empty key set.
			_, enc := rsaMember(t, "enc-rsa", "enc")
			_, noKid := rsaMember(t, "", "sig")
			issuer.publishRaw(`{"keys":[` + k1 + `,` + enc + `,` + noKid + `]}`)

			now = now.Add(oidcjwks.DefaultTTL + time.Second)
			got, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
			require.NoError(t, err)
			assert.Equal(t, &original.PublicKey, got)

			now = now.Add(oidcjwks.StaleKeyGrace)
			_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
			require.ErrorIs(t, err, oidcjwks.ErrFetch)
		})
	}
}

func TestKeySetAcceptsAJWKSWithoutUsableKeysWhenEveryMemberParses(t *testing.T) {
	issuer := newIssuerServer(t)
	issuer.publish(t, "k1")
	now := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	keys := oidcjwks.New(issuer.server.Client(), func() time.Time { return now })
	_, err := keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.NoError(t, err)

	// Unchanged from before members were parsed one by one: with nothing skipped,
	// a document that withdraws every signing key is taken at its word.
	_, enc := rsaMember(t, "enc-rsa", "enc")
	issuer.publishRaw(`{"keys":[` + enc + `]}`)
	now = now.Add(oidcjwks.DefaultTTL + time.Second)
	_, err = keys.VerificationKey(context.Background(), issuer.server.URL, "k1")
	require.ErrorIs(t, err, auth.ErrInvalidToken)
}
