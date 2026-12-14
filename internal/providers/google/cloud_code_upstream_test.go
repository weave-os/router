package google_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers/google"
)

func TestCloudCodeUpstreamForwardsOnlyTheGoogleSignIn(t *testing.T) {
	var gotPath, gotQuery, gotBody string
	var gotHeader http.Header
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotPath, gotQuery, gotBody, gotHeader = r.URL.Path, r.URL.RawQuery, string(raw), r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "2")
		w.Header().Set("Server", "fixture")
		w.Header().Set("Set-Cookie", "fixture=value")
		w.Header().Set("Access-Control-Allow-Origin", "https://example.invalid")
		_, _ = w.Write([]byte(`{"currentTier":{"id":"free-tier"}}`))
	}))
	defer upstreamServer.Close()
	upstream, err := google.NewCloudCodeUpstream(upstreamServer.URL)
	require.NoError(t, err)

	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/loadCodeAssist?x=1", strings.NewReader(`{"metadata":{}}`))
	request.Header.Set("Authorization", "Bearer google-oauth-token")
	request.Header.Set("X-Weave-Router-Key", "rk_secret")
	request.Header.Set("X-App", "antigravity")
	request.Header.Set("User-Agent", "antigravity/hub/2.36.0")
	recorder := httptest.NewRecorder()
	upstream.Forward(recorder, request, "/v1internal:loadCodeAssist")

	assert.Equal(t, "/v1internal:loadCodeAssist", gotPath)
	assert.Equal(t, "x=1", gotQuery)
	assert.JSONEq(t, `{"metadata":{}}`, gotBody)
	assert.Equal(t, "Bearer google-oauth-token", gotHeader.Get("Authorization"))
	assert.Equal(t, "antigravity/hub/2.36.0", gotHeader.Get("User-Agent"))
	assert.Empty(t, gotHeader.Get("X-Weave-Router-Key"))
	assert.Empty(t, gotHeader.Get("X-App"))
	assert.Empty(t, gotHeader.Get("X-Forwarded-For"))
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	assert.Equal(t, "2", recorder.Header().Get("Retry-After"))
	for _, name := range []string{"Server", "Set-Cookie", "Access-Control-Allow-Origin"} {
		assert.Empty(t, recorder.Header().Get(name), name)
	}
	assert.JSONEq(t, `{"currentTier":{"id":"free-tier"}}`, recorder.Body.String())
}

func TestCloudCodeUpstreamAppliesOriginPolicyToTrailers(t *testing.T) {
	upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Trailer", "X-Fixture-Metric, Server")
		_, _ = io.WriteString(w, "fixture response")
		w.Header().Set("X-Fixture-Metric", "kept")
		w.Header().Set("Server", "internal fixture")
	}))
	defer upstreamServer.Close()
	upstream, err := google.NewCloudCodeUpstream(upstreamServer.URL)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	upstream.Forward(recorder, httptest.NewRequest(http.MethodPost, "/fixture", nil), "/fixture")
	result := recorder.Result()
	defer result.Body.Close()
	assert.Equal(t, http.StatusOK, result.StatusCode)
	assert.Equal(t, "fixture response", recorder.Body.String())
	assert.Equal(t, "X-Fixture-Metric", result.Header.Get("Trailer"))
	assert.Equal(t, "kept", result.Trailer.Get("X-Fixture-Metric"))
	assert.Empty(t, result.Trailer.Get("Server"))
}
