package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/auth"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	staticGatewayIssuer   = "example-gateway"
	staticGatewayAudience = "router.example.test"
)

func publicKeyPEM(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func keyFingerprint(t *testing.T, key any, encoding *base64.Encoding) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	require.NoError(t, err)
	sum := sha256.Sum256(der)
	return "SHA256:" + encoding.EncodeToString(sum[:])
}

type staticGatewayFixture struct {
	issuer  sessionIssuerFixture
	signing *rsa.PrivateKey
	rotated *rsa.PrivateKey
}

func newStaticGatewayFixture(t *testing.T) staticGatewayFixture {
	t.Helper()
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	rotated, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return staticGatewayFixture{issuer: newSessionIssuerFixture(t), signing: signing, rotated: rotated}
}

func (f staticGatewayFixture) entry(t *testing.T, mutate func(map[string]any)) map[string]any {
	t.Helper()
	entry := map[string]any{
		"issuer":             staticGatewayIssuer,
		"audience":           staticGatewayAudience,
		"subjects":           []string{staticGatewayIssuer},
		"algorithms":         []string{"RS256"},
		"max_lifetime":       "5m",
		"leeway":             "60s",
		"session_issuer_kid": f.issuer.kid,
		"public_keys":        []string{publicKeyPEM(t, &f.signing.PublicKey), publicKeyPEM(t, &f.rotated.PublicKey)},
	}
	if mutate != nil {
		mutate(entry)
	}
	return entry
}

func parseIssuers(t *testing.T, entries ...map[string]any) ([]auth.UpstreamGatewayIssuer, error) {
	t.Helper()
	raw, err := json.Marshal(entries)
	require.NoError(t, err)
	return auth.ParseUpstreamGatewayIssuers(string(raw))
}

func (f staticGatewayFixture) service(t *testing.T, issuers []auth.UpstreamGatewayIssuer, keys auth.OIDCKeySet) *auth.Service {
	t.Helper()
	svc, _ := f.issuer.service(t)
	return svc.WithUpstreamGatewayIssuers(issuers, keys)
}

func (f staticGatewayFixture) claims() jwt.RegisteredClaims {
	return jwt.RegisteredClaims{
		Issuer:    staticGatewayIssuer,
		Subject:   staticGatewayIssuer,
		Audience:  jwt.ClaimStrings{staticGatewayAudience},
		IssuedAt:  jwt.NewNumericDate(sessionClock.Add(-time.Minute)),
		ExpiresAt: jwt.NewNumericDate(sessionClock.Add(4 * time.Minute)),
		ID:        "jti-static-1",
	}
}

func signStatic(t *testing.T, method jwt.SigningMethod, key *rsa.PrivateKey, kid string, claims jwt.RegisteredClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	token.Header["kid"] = kid
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

func TestParseUpstreamGatewayIssuers_StaticKeys(t *testing.T) {
	f := newStaticGatewayFixture(t)
	issuers, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	require.Len(t, issuers, 1)
	issuer := issuers[0]
	assert.Equal(t, staticGatewayIssuer, issuer.Issuer)
	assert.Equal(t, 60*time.Second, issuer.Leeway)
	assert.Equal(t, 5*time.Minute, issuer.MaxLifetime)
	assert.False(t, issuer.UsesOIDCDiscovery(), "a static-key issuer never fetches discovery or JWKS")
	require.Len(t, issuer.PublicKeys, 2)
	assert.Equal(t, keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding), issuer.PublicKeys[0].KID)
	assert.Equal(t, keyFingerprint(t, &f.rotated.PublicKey, base64.RawURLEncoding), issuer.PublicKeys[1].KID)
	assert.Equal(t, []auth.UpstreamGatewaySurface{auth.UpstreamGatewaySurfaceRoute}, issuer.Surfaces)

	oidc, err := auth.ParseUpstreamGatewayIssuers(`[{"issuer_url":"https://issuer.gateway.example","audience":"a","subjects":["s"],"session_issuer_kid":"k"}]`)
	require.NoError(t, err)
	assert.True(t, oidc[0].UsesOIDCDiscovery())
	assert.Equal(t, auth.DefaultUpstreamGatewayLeeway, oidc[0].Leeway)
	assert.Equal(t, 30*time.Second, auth.DefaultUpstreamGatewayLeeway)

	pkcs1 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&f.signing.PublicKey)}))
	fromPKCS1, err := parseIssuers(t, f.entry(t, func(e map[string]any) { e["public_keys"] = []string{pkcs1} }))
	require.NoError(t, err)
	assert.Equal(t, keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding), fromPKCS1[0].PublicKeys[0].KID, "the kid is the fingerprint of the SubjectPublicKeyInfo DER whatever the PEM type")

	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	_, err = parseIssuers(t, f.entry(t, func(e map[string]any) {
		e["public_keys"] = []string{publicKeyPEM(t, &ecKey.PublicKey)}
		e["algorithms"] = []string{"ES256"}
	}))
	require.NoError(t, err)
}

func TestParseUpstreamGatewayIssuers_RejectsInvalidStaticKeys(t *testing.T) {
	f := newStaticGatewayFixture(t)
	weak, err := rsa.GenerateKey(rand.Reader, auth.MinUpstreamGatewayRSAKeyBits/2)
	require.NoError(t, err)
	cert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not a key")}))
	for name, mutate := range map[string]func(map[string]any){
		"rsa key under 2048 bits":     func(e map[string]any) { e["public_keys"] = []string{publicKeyPEM(t, &weak.PublicKey)} },
		"no public keys":              func(e map[string]any) { e["public_keys"] = []string{} },
		"public keys missing":         func(e map[string]any) { delete(e, "public_keys") },
		"not pem":                     func(e map[string]any) { e["public_keys"] = []string{"ssh-rsa AAAA"} },
		"unsupported pem block":       func(e map[string]any) { e["public_keys"] = []string{cert} },
		"trailing data after the key": func(e map[string]any) { e["public_keys"] = []string{publicKeyPEM(t, &f.signing.PublicKey) + "junk"} },
		"duplicate key": func(e map[string]any) {
			e["public_keys"] = []string{publicKeyPEM(t, &f.signing.PublicKey), publicKeyPEM(t, &f.signing.PublicKey)}
		},
		"issuer and issuer_url":           func(e map[string]any) { e["issuer_url"] = "https://issuer.gateway.example" },
		"blank issuer":                    func(e map[string]any) { e["issuer"] = " " },
		"public keys with oidc discovery": func(e map[string]any) { delete(e, "issuer"); e["issuer_url"] = "https://issuer.gateway.example" },
		"zero leeway":                     func(e map[string]any) { e["leeway"] = "0s" },
		"negative leeway":                 func(e map[string]any) { e["leeway"] = "-1s" },
		"leeway over five minutes":        func(e map[string]any) { e["leeway"] = "6m" },
		"unparseable leeway":              func(e map[string]any) { e["leeway"] = "a minute" },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseIssuers(t, f.entry(t, mutate))
			require.ErrorIs(t, err, auth.ErrInvalidUpstreamGatewayIssuer)
		})
	}

	t.Run("same issuer as an oidc entry", func(t *testing.T) {
		_, err := parseIssuers(t, f.entry(t, nil), map[string]any{
			"issuer_url": "https://issuer.gateway.example", "audience": "a", "subjects": []string{"s"}, "session_issuer_kid": "other",
		}, f.entry(t, func(e map[string]any) { e["session_issuer_kid"] = "third" }))
		require.ErrorIs(t, err, auth.ErrInvalidUpstreamGatewayIssuer)
	})
}

func TestVerifyUpstreamGatewayToken_StaticKeyIssuer(t *testing.T) {
	f := newStaticGatewayFixture(t)
	issuers, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	svc := f.service(t, issuers, nil)

	for name, kid := range map[string]string{
		"base64url kid":             keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding),
		"padded base64url kid":      keyFingerprint(t, &f.signing.PublicKey, base64.URLEncoding),
		"standard base64 kid":       keyFingerprint(t, &f.signing.PublicKey, base64.StdEncoding),
		"unpadded standard base64":  keyFingerprint(t, &f.signing.PublicKey, base64.RawStdEncoding),
		"rotated key, base64url":    "",
		"rotated key, std base64":   "",
		"expired within the leeway": keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding),
	} {
		t.Run(name, func(t *testing.T) {
			signing, claims := f.signing, f.claims()
			switch name {
			case "rotated key, base64url":
				signing, kid = f.rotated, keyFingerprint(t, &f.rotated.PublicKey, base64.RawURLEncoding)
			case "rotated key, std base64":
				signing, kid = f.rotated, keyFingerprint(t, &f.rotated.PublicKey, base64.StdEncoding)
			case "expired within the leeway":
				claims.IssuedAt = jwt.NewNumericDate(sessionClock.Add(-5*time.Minute - 45*time.Second))
				claims.ExpiresAt = jwt.NewNumericDate(sessionClock.Add(-45 * time.Second))
			}
			inst, key, _, _, principal, err := svc.VerifyUpstreamGatewayToken(context.Background(), signStatic(t, jwt.SigningMethodRS256, signing, kid, claims))
			require.NoError(t, err)
			assert.Equal(t, f.issuer.inst, inst)
			assert.Equal(t, f.issuer.apiKey.ID, key.ID)
			require.NotNil(t, principal)
			assert.Equal(t, staticGatewayIssuer, principal.Issuer)
			assert.Equal(t, staticGatewayIssuer, principal.Subject)
			assert.True(t, principal.Serves(auth.UpstreamGatewaySurfaceRoute))
			assert.False(t, principal.Serves(auth.UpstreamGatewaySurfaceMessages))
		})
	}
}

func TestVerifyUpstreamGatewayToken_StaticKeyIssuerRejectsInvalidTokens(t *testing.T) {
	f := newStaticGatewayFixture(t)
	issuers, err := parseIssuers(t, f.entry(t, nil))
	require.NoError(t, err)
	svc := f.service(t, issuers, nil)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	kid := keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding)
	with := func(mutate func(*jwt.RegisteredClaims)) string {
		claims := f.claims()
		mutate(&claims)
		return signStatic(t, jwt.SigningMethodRS256, f.signing, kid, claims)
	}
	cases := map[string]struct {
		token  string
		reason auth.RejectionReason
	}{
		"expired past the leeway": {with(func(c *jwt.RegisteredClaims) {
			c.IssuedAt = jwt.NewNumericDate(sessionClock.Add(-6 * time.Minute))
			c.ExpiresAt = jwt.NewNumericDate(sessionClock.Add(-61 * time.Second))
		}), auth.RejectionExpired},
		"lifetime over max_lifetime": {with(func(c *jwt.RegisteredClaims) { c.ExpiresAt = jwt.NewNumericDate(sessionClock.Add(5 * time.Minute)) }), auth.RejectionLifetimeExceedsMax},
		"issued in the future":       {with(func(c *jwt.RegisteredClaims) { c.IssuedAt = jwt.NewNumericDate(sessionClock.Add(2 * time.Minute)) }), auth.RejectionIssuedInFuture},
		"missing issued at":          {with(func(c *jwt.RegisteredClaims) { c.IssuedAt = nil }), auth.RejectionMissingClaim},
		"not yet valid":              {with(func(c *jwt.RegisteredClaims) { c.NotBefore = jwt.NewNumericDate(sessionClock.Add(2 * time.Minute)) }), auth.RejectionNotYetValid},
		"wrong audience":             {with(func(c *jwt.RegisteredClaims) { c.Audience = jwt.ClaimStrings{"beta." + staticGatewayAudience} }), auth.RejectionBadAudience},
		"wrong issuer":               {with(func(c *jwt.RegisteredClaims) { c.Issuer = "other-gateway" }), auth.RejectionUnknownIssuer},
		"subject not allowed":        {with(func(c *jwt.RegisteredClaims) { c.Subject = "someone-else" }), auth.RejectionSubjectNotAllowed},
		"missing expiry":             {with(func(c *jwt.RegisteredClaims) { c.ExpiresAt = nil }), auth.RejectionMissingClaim},
		"unknown kid": {signStatic(t, jwt.SigningMethodRS256, other, keyFingerprint(t, &other.PublicKey, base64.RawURLEncoding), f.claims()),
			auth.RejectionUnknownKID},
		"configured kid, other key": {signStatic(t, jwt.SigningMethodRS256, other, kid, f.claims()), auth.RejectionBadSignature},
		"kid of the other configured key": {signStatic(t, jwt.SigningMethodRS256, f.signing,
			keyFingerprint(t, &f.rotated.PublicKey, base64.RawURLEncoding), f.claims()), auth.RejectionBadSignature},
		"kid without SHA256 prefix": {signStatic(t, jwt.SigningMethodRS256, f.signing, kid[len("SHA256:"):], f.claims()), auth.RejectionUnknownKID},
		"missing kid":               {signStatic(t, jwt.SigningMethodRS256, f.signing, "", f.claims()), auth.RejectionMissingKID},
		"algorithm not pinned":      {signStatic(t, jwt.SigningMethodPS256, f.signing, kid, f.claims()), auth.RejectionDisallowedAlgorithm},
		"malformed payload":         {"eyJhbGciOiJSUzI1NiJ9.not-json.c2ln", auth.RejectionMalformedToken},
		"oversized token":           {"eyJhbGciOiJSUzI1NiJ9." + strings.Repeat("a", auth.UpstreamGatewayTokenMaxBytes) + ".c2ln", auth.RejectionTokenTooLarge},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, _, _, principal, err := svc.VerifyUpstreamGatewayToken(context.Background(), tc.token)
			require.ErrorIs(t, err, auth.ErrInvalidToken)
			assert.Equal(t, tc.reason, auth.RejectionReasonOf(err))
			assert.NotContains(t, err.Error(), tc.token, "rejection errors never carry the token")
			assert.Nil(t, principal)
		})
	}
}

func TestVerifyUpstreamGatewayToken_RejectsWhenNoIssuerIsConfigured(t *testing.T) {
	f := newStaticGatewayFixture(t)
	svc := f.service(t, nil, nil)
	token := signStatic(t, jwt.SigningMethodRS256, f.signing, keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding), f.claims())
	_, _, _, _, _, err := svc.VerifyUpstreamGatewayToken(context.Background(), token)
	require.ErrorIs(t, err, auth.ErrInvalidToken)
	assert.Equal(t, auth.RejectionNoIssuersConfigured, auth.RejectionReasonOf(err))
}

func TestVerifyUpstreamGatewayToken_StaticAndOIDCIssuersCoexist(t *testing.T) {
	f := newStaticGatewayFixture(t)
	oidc := newGatewayFixture(t)
	static, err := parseIssuers(t, f.entry(t, func(e map[string]any) { e["session_issuer_kid"] = "static-issuer-kid" }))
	require.NoError(t, err)
	svc := oidc.service(t)
	svc = svc.WithUpstreamGatewayIssuers(append([]auth.UpstreamGatewayIssuer{oidc.config}, static...),
		fakeOIDCKeySet{gatewayIssuerURL + "#" + gatewayKID: &oidc.signing.PublicKey})

	_, _, _, _, principal, err := svc.VerifyUpstreamGatewayToken(context.Background(), oidc.sign(t, oidc.claims(), nil))
	require.NoError(t, err, "an OIDC issuer keeps verifying through its JWKS when a static issuer is configured")
	assert.Equal(t, gatewayIssuerURL, principal.Issuer)

	kid := keyFingerprint(t, &f.signing.PublicKey, base64.RawURLEncoding)
	_, _, _, _, _, err = svc.VerifyUpstreamGatewayToken(context.Background(), signStatic(t, jwt.SigningMethodRS256, f.signing, kid, f.claims()))
	require.ErrorIs(t, err, auth.ErrInvalidToken, "the static issuer binds an unregistered session issuer, so it fails closed")
}

func TestVerifyUpstreamGatewayToken_LeewayIsPerIssuer(t *testing.T) {
	f := newGatewayFixture(t)
	claims := f.claims()
	claims.IssuedAt = jwt.NewNumericDate(sessionClock.Add(-10 * time.Minute))
	claims.ExpiresAt = jwt.NewNumericDate(sessionClock.Add(-45 * time.Second))
	token := f.sign(t, claims, nil)

	_, _, _, _, _, err := f.service(t).VerifyUpstreamGatewayToken(context.Background(), token)
	require.ErrorIs(t, err, auth.ErrInvalidToken, "the default 30s leeway rejects a token 45s past exp")

	f.config.Leeway = time.Minute
	_, _, _, _, _, err = f.service(t).VerifyUpstreamGatewayToken(context.Background(), token)
	require.NoError(t, err)
}
