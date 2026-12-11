package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server"
)

// Antigravity's User-Agent is the generic google-genai Go SDK, so the
// installer points its base URL at /v1beta/antigravity and the prefix is the
// only signal that names the client. The segment rides under /v1beta because
// the hosted edge forwards /v1beta/* to this backend but not /antigravity/*
// (#3057); the bare /antigravity prefix is the pre-carrier launcher shape.
func TestClientPathPrefixesIdentifyAntigravity(t *testing.T) {
	for _, test := range []struct {
		name, path, xApp                      string
		wantPath, wantRawQuery, wantClientApp string
	}{
		{name: "antigravity prefix", path: "/antigravity/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse", wantPath: "/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent", wantRawQuery: "alt=sse", wantClientApp: requestcontext.ClientAppAntigravity},
		{name: "prefix overrides a client header", path: "/antigravity/v1beta/models/m:generateContent", xApp: "codex", wantPath: "/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppAntigravity},
		{name: "unprefixed path untouched", path: "/v1beta/models/m:generateContent", wantPath: "/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppGeminiCLI},
		{name: "cloud code rpc without antigravity prefix untouched", path: "/v1internal:loadCodeAssist", wantPath: "/v1internal:loadCodeAssist", wantClientApp: requestcontext.ClientAppGeminiCLI},
		{name: "lookalike prefix untouched", path: "/antigravityx/v1beta/models/m:generateContent", wantPath: "/antigravityx/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppGeminiCLI},
		{name: "v1beta carrier prefix", path: "/v1beta/antigravity/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse", wantPath: "/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent", wantRawQuery: "alt=sse", wantClientApp: requestcontext.ClientAppAntigravity},
		{name: "v1beta carrier lookalike untouched", path: "/v1beta/antigravityx/v1beta/models/m:generateContent", wantPath: "/v1beta/antigravityx/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppGeminiCLI},
	} {
		t.Run(test.name, func(t *testing.T) {
			var gotPath, gotRawQuery, gotClientApp string
			handler := server.WithClientPathPrefixes(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				gotPath, gotRawQuery = r.URL.Path, r.URL.RawQuery
				gotClientApp = requestcontext.ClientIdentityFromHeaders(r.Header).ClientApp
			}))
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, test.path, nil)
			request.Header.Set("User-Agent", "google-genai-sdk/1.79.1 gl-go/go1.28")
			if test.xApp != "" {
				request.Header.Set("X-App", test.xApp)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)

			assert.Equal(t, test.wantPath, gotPath)
			assert.Equal(t, test.wantClientApp, gotClientApp)
			assert.Equal(t, test.wantRawQuery, gotRawQuery)
		})
	}
}

// The Antigravity App cannot send custom headers, so its Cloud Code base URL
// carries the router key as a path segment that must never reach routing,
// logs or the upstream.
func TestClientPathPrefixesMoveAntigravityPathKeyToHeader(t *testing.T) {
	for _, test := range []struct {
		name, path                      string
		wantPath, wantRawQuery, wantKey string
	}{
		{name: "path key", path: "/antigravity/k/rk_path_key/v1internal:streamGenerateContent?alt=sse", wantPath: "/v1internal/rpc/streamGenerateContent", wantRawQuery: "alt=sse", wantKey: "rk_path_key"},
		{name: "cloud code resource path", path: "/antigravity/k/rk_path_key/v1internal/cascadeNuxes?page_size=1000", wantPath: "/v1internal/cascadeNuxes", wantRawQuery: "page_size=1000", wantKey: "rk_path_key"},
		{name: "empty key segment untouched", path: "/antigravity/k//v1internal:loadCodeAssist", wantPath: "/k//v1internal:loadCodeAssist"},
		{name: "key without a following path", path: "/antigravity/k/rk_path_key", wantPath: "/", wantKey: "rk_path_key"},
		{name: "v1beta carrier path key", path: "/v1beta/antigravity/k/rk_path_key/v1internal:loadCodeAssist", wantPath: "/v1internal/rpc/loadCodeAssist", wantKey: "rk_path_key"},
		{name: "v1beta carrier cloud code resource path", path: "/v1beta/antigravity/k/rk_path_key/v1internal/cascadeNuxes?page_size=1000", wantPath: "/v1internal/cascadeNuxes", wantRawQuery: "page_size=1000", wantKey: "rk_path_key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var gotPath, gotRawQuery, gotRequestURI, gotKey, gotClientApp string
			handler := server.WithClientPathPrefixes(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				gotPath, gotRawQuery, gotRequestURI = r.URL.Path, r.URL.RawQuery, r.RequestURI
				gotKey = r.Header.Get("X-Weave-Router-Key")
				gotClientApp = requestcontext.ClientIdentityFromHeaders(r.Header).ClientApp
			}))
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, test.path, nil)
			request.Header.Set("X-Weave-Router-Key", "rk_header_key")
			handler.ServeHTTP(httptest.NewRecorder(), request)

			assert.Equal(t, test.wantPath, gotPath)
			assert.Equal(t, test.wantRawQuery, gotRawQuery)
			assert.Equal(t, requestcontext.ClientAppAntigravity, gotClientApp)
			if test.wantKey != "" {
				assert.NotContains(t, gotRequestURI, test.wantKey, "the raw request target is dumped by panic recovery")
				assert.Equal(t, test.wantKey, gotKey)
			} else {
				assert.Equal(t, "rk_header_key", gotKey)
			}
		})
	}
}

func TestClientPathPrefixesDropClientSuppliedCloudCodeCredentials(t *testing.T) {
	var got http.Header
	handler := server.WithClientPathPrefixes(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	req.Header.Set(requestcontext.CloudCodeAuthorizationHeader, "Bearer google-oauth-token")
	req.Header.Set(requestcontext.CloudCodeProjectHeader, "project-1")

	handler.ServeHTTP(httptest.NewRecorder(), req)

	assert.Empty(t, got.Get(requestcontext.CloudCodeAuthorizationHeader))
	assert.Empty(t, got.Get(requestcontext.CloudCodeProjectHeader))
}
