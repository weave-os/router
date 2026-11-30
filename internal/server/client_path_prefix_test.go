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
// installer points its base URL at /antigravity and the prefix is the only
// signal that names the client.
func TestClientPathPrefixesIdentifyAntigravity(t *testing.T) {
	for _, test := range []struct {
		name, path, xApp                      string
		wantPath, wantRawQuery, wantClientApp string
	}{
		{name: "antigravity prefix", path: "/antigravity/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse", wantPath: "/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent", wantRawQuery: "alt=sse", wantClientApp: requestcontext.ClientAppAntigravity},
		{name: "prefix overrides a client header", path: "/antigravity/v1beta/models/m:generateContent", xApp: "codex", wantPath: "/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppAntigravity},
		{name: "unprefixed path untouched", path: "/v1beta/models/m:generateContent", wantPath: "/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppGeminiCLI},
		{name: "lookalike prefix untouched", path: "/antigravityx/v1beta/models/m:generateContent", wantPath: "/antigravityx/v1beta/models/m:generateContent", wantClientApp: requestcontext.ClientAppGeminiCLI},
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
