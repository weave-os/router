package admin_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type gatewayIssuerStore struct {
	records map[string]auth.UpstreamGatewayIssuerRecord
}

func (s *gatewayIssuerStore) ListUpstreamGatewayIssuers(context.Context) ([]auth.UpstreamGatewayIssuerRecord, error) {
	out := make([]auth.UpstreamGatewayIssuerRecord, 0, len(s.records))
	for _, record := range s.records {
		out = append(out, record)
	}
	return out, nil
}

func (s *gatewayIssuerStore) UpsertUpstreamGatewayIssuer(_ context.Context, record auth.UpstreamGatewayIssuerRecord) error {
	record.PublicKeys = s.records[record.Issuer].PublicKeys
	s.records[record.Issuer] = record
	return nil
}

func (s *gatewayIssuerStore) DisableUpstreamGatewayIssuer(_ context.Context, issuer string) error {
	record, ok := s.records[issuer]
	if !ok {
		return auth.ErrUpstreamGatewayIssuerNotFound
	}
	record.Disabled = true
	s.records[issuer] = record
	return nil
}

func (s *gatewayIssuerStore) DeleteUpstreamGatewayIssuer(_ context.Context, issuer string) error {
	if _, ok := s.records[issuer]; !ok {
		return auth.ErrUpstreamGatewayIssuerNotFound
	}
	delete(s.records, issuer)
	return nil
}

func (s *gatewayIssuerStore) ListRetiredUpstreamGatewaySessionIssuerKIDs(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

func (s *gatewayIssuerStore) AddUpstreamGatewayPublicKey(_ context.Context, issuer string, key auth.UpstreamGatewayPublicKeyRecord) error {
	record, ok := s.records[issuer]
	if !ok {
		return auth.ErrUpstreamGatewayIssuerNotFound
	}
	record.PublicKeys = append(record.PublicKeys, key)
	s.records[issuer] = record
	return nil
}

func (s *gatewayIssuerStore) RevokeUpstreamGatewayPublicKey(_ context.Context, issuer, kid string) error {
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

type gatewaySessionIssuerKeys struct{ auth.APIKeyRepository }

func (gatewaySessionIssuerKeys) GetActiveByHashWithInstallation(_ context.Context, hash string) (*auth.APIKey, *auth.Installation, error) {
	if hash != auth.SessionIssuerKeyHash("session-kid") {
		return nil, nil, sql.ErrNoRows
	}
	return &auth.APIKey{ID: "issuer-key", InstallationID: "installation", Scope: auth.ScopeSessionIssuer, IssuerPublicKey: make([]byte, ed25519.PublicKeySize)},
		&auth.Installation{ID: "installation"}, nil
}

func gatewayIssuerEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	clock := func() time.Time { return time.Unix(0, 0) }
	authSvc := auth.NewService(&fastModeInstallationRepo{}, gatewaySessionIssuerKeys{}, nil, nil, auth.NoOpAPIKeyCache{}, nil, clock).
		WithUpstreamGatewayIssuerStore(&gatewayIssuerStore{records: map[string]auth.UpstreamGatewayIssuerRecord{}}, clock)
	engine := gin.New()
	engine.GET("/upstream-gateway-issuers", admin.InternalListUpstreamGatewayIssuersHandler(authSvc))
	engine.PUT("/upstream-gateway-issuers", admin.InternalUpsertUpstreamGatewayIssuerHandler(authSvc))
	engine.POST("/upstream-gateway-issuers/disable", admin.InternalDisableUpstreamGatewayIssuerHandler(authSvc))
	engine.POST("/upstream-gateway-issuers/delete", admin.InternalDeleteUpstreamGatewayIssuerHandler(authSvc))
	engine.POST("/upstream-gateway-issuers/public-keys", admin.InternalAddUpstreamGatewayPublicKeyHandler(authSvc))
	engine.POST("/upstream-gateway-issuers/public-keys/revoke", admin.InternalRevokeUpstreamGatewayPublicKeyHandler(authSvc))
	return engine
}

func serveGatewayIssuer(t *testing.T, engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestInternalUpstreamGatewayIssuerLifecycle(t *testing.T) {
	engine := gatewayIssuerEngine(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	publicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	privatePEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))

	rec := serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/public-keys", map[string]string{"issuer": "example-gateway", "public_key_pem": publicPEM})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	rec = serveGatewayIssuer(t, engine, http.MethodPut, "/upstream-gateway-issuers", map[string]any{
		"issuer": "example-gateway", "audience": "router.example.test", "subjects": []string{"example-gateway"},
		"algorithms": []string{"RS256"}, "max_lifetime_seconds": 300, "leeway_seconds": 60, "session_issuer_kid": "session-kid",
	})
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = serveGatewayIssuer(t, engine, http.MethodPut, "/upstream-gateway-issuers", map[string]any{
		"issuer": "other-gateway", "audience": "router.example.test", "subjects": []string{"other-gateway"},
		"algorithms": []string{"RS256"}, "max_lifetime_seconds": 300, "leeway_seconds": 60, "session_issuer_kid": "unregistered-kid",
	})
	require.Equal(t, http.StatusBadRequest, rec.Code, "an issuer must bind to a registered session issuer")
	rec = serveGatewayIssuer(t, engine, http.MethodPut, "/upstream-gateway-issuers", map[string]any{"issuer": "example-gateway", "algorithms": []string{"HS256"}})
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/public-keys", map[string]string{"issuer": "example-gateway", "public_key_pem": privatePEM})
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "PRIVATE KEY-----")

	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/public-keys", map[string]string{"issuer": "example-gateway", "public_key_pem": publicPEM})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var added struct {
		KID string `json:"kid"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &added))
	assert.Regexp(t, `^SHA256:[A-Za-z0-9_-]{43}$`, added.KID)

	rec = serveGatewayIssuer(t, engine, http.MethodGet, "/upstream-gateway-issuers", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), added.KID)
	assert.NotContains(t, rec.Body.String(), "BEGIN PUBLIC KEY", "listing returns key ids, not key material")
	assert.Contains(t, rec.Body.String(), `"surfaces":["route"]`)

	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/public-keys/revoke", map[string]string{"issuer": "example-gateway", "kid": added.KID})
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/public-keys/revoke", map[string]string{"issuer": "example-gateway", "kid": added.KID})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/disable", map[string]string{"issuer": "example-gateway"})
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/disable", map[string]string{"issuer": "missing"})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/delete", map[string]string{"issuer": "example-gateway"})
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	rec = serveGatewayIssuer(t, engine, http.MethodGet, "/upstream-gateway-issuers", nil)
	assert.NotContains(t, rec.Body.String(), "example-gateway")
	rec = serveGatewayIssuer(t, engine, http.MethodPost, "/upstream-gateway-issuers/delete", map[string]string{"issuer": "example-gateway"})
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}
