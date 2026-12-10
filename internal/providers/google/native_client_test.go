package google_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/google"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeClient_GenerateContentURLAndAuth(t *testing.T) {
	var (
		gotPath  string
		gotKey   string
		gotBody  []byte
		gotQuery string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-goog-api-key")
		gotQuery = r.URL.RawQuery
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`))
	}))
	defer upstream.Close()

	c := google.NewNativeClient("test-key", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{
		Body:    []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
		Headers: make(http.Header),
	}
	err := c.Proxy(context.Background(), router.Decision{Model: "gemini-3.1-flash-lite-preview"}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "/v1beta/models/gemini-3.1-flash-lite-preview:generateContent", gotPath)
	assert.Equal(t, "test-key", gotKey)
	assert.Empty(t, gotQuery, "non-streaming requests must not carry alt=sse")
	var bodyMap map[string]any
	require.NoError(t, json.Unmarshal(gotBody, &bodyMap))
	assert.NotNil(t, bodyMap["contents"])
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestNativeClient_StreamingHintFlipsToStreamGenerateContent(t *testing.T) {
	var gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`data: {"candidates":[{"content":{"parts":[{"text":"x"}]}}]}` + "\n\n"))
	}))
	defer upstream.Close()

	c := google.NewNativeClient("k", upstream.URL)
	rec := httptest.NewRecorder()
	prep := providers.PreparedRequest{Body: []byte(`{"contents":[]}`), Headers: make(http.Header)}
	prep.Headers.Set(translate.GeminiStreamHintHeader, "true")
	err := c.Proxy(context.Background(), router.Decision{Model: "gemini-x"},
		prep, rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", strings.NewReader("")))
	require.NoError(t, err)

	assert.Equal(t, "/v1beta/models/gemini-x:streamGenerateContent", gotPath)
	assert.Equal(t, "alt=sse", gotQuery)
}

func TestNativeClient_StreamHintHeaderStrippedFromUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Synthetic hint header is an internal signal; must not reach Gemini.
		assert.Empty(t, r.Header.Get(translate.GeminiStreamHintHeader))
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	c := google.NewNativeClient("k", upstream.URL)
	rec := httptest.NewRecorder()
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}
	prep.Headers.Set(translate.GeminiStreamHintHeader, "true")
	_ = c.Proxy(context.Background(), router.Decision{Model: "g"}, prep, rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", strings.NewReader("")))
}

func TestNativeClient_BYOKCredentialsOverrideDeploymentKey(t *testing.T) {
	var gotKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-goog-api-key")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	c := google.NewNativeClient("deployment-key", upstream.URL)
	ctx := context.WithValue(context.Background(),
		requestcontext.CredentialsContextKey{},
		&requestcontext.Credentials{APIKey: []byte("byok-key")})

	rec := httptest.NewRecorder()
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}
	_ = c.Proxy(ctx, router.Decision{Model: "g"}, prep, rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", strings.NewReader("")))
	assert.Equal(t, "byok-key", gotKey,
		"BYOK credentials on context must take precedence over the deployment-level key")
}

func TestNativeClient_DefaultBaseURL(t *testing.T) {
	c := google.NewNativeClient("k", "")
	assert.Equal(t, "https://generativelanguage.googleapis.com", google.NativeBaseURL)
	_ = c
}

func TestNativeClient_BuffersNon2xxBeforeTouchingDownstream(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Upstream-Request", "redacted-id")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"retry later"}}`))
			}))
			defer upstream.Close()

			client := google.NewNativeClient("k", upstream.URL)
			rec := httptest.NewRecorder()
			err := client.Proxy(context.Background(), router.Decision{Model: "gemini-x"},
				providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}, rec,
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", nil))

			var upstreamErr *providers.UpstreamErrorResponse
			require.ErrorAs(t, err, &upstreamErr)
			assert.Equal(t, status, upstreamErr.Status)
			assert.Equal(t, "redacted-id", upstreamErr.Headers.Get("X-Upstream-Request"))
			assert.Equal(t, 0, rec.Body.Len(), "retry classification must happen before downstream commitment")
			assert.Empty(t, rec.Header().Get("X-Upstream-Request"))
			assert.Equal(t, providers.IsRetryableStatus(status), providers.IsRetryable(err))
		})
	}
}

func TestPassthrough_ErrorStatusLogsThroughContextLogger(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error"}}`))
	}))
	defer upstream.Close()

	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)).With("request_id", "req-bound"))
	clientReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models", strings.NewReader(`{}`))
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}

	err := google.NewNativeClient("test-key", upstream.URL).Passthrough(ctx, prep, httptest.NewRecorder(), clientReq)

	var statusErr *providers.UpstreamStatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Contains(t, logs.String(), `"request_id":"req-bound"`)
	assert.Contains(t, logs.String(), `"status":400`)
}

func TestPassthrough_RewritesClientPathOntoV1Beta(t *testing.T) {
	cases := []struct {
		name       string
		clientPath string
		wantPath   string
	}{
		{name: "v1 prefix", clientPath: "/v1/models/gemini-2.5-pro:countTokens", wantPath: "/v1beta/models/gemini-2.5-pro:countTokens"},
		{name: "bare models path", clientPath: "/models/gemini-2.5-pro", wantPath: "/v1beta/models/gemini-2.5-pro"},
		{name: "already v1beta", clientPath: "/v1beta/models", wantPath: "/v1beta/models"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotQuery string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
				w.WriteHeader(http.StatusOK)
			}))
			defer upstream.Close()

			clientReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tc.clientPath+"?pageSize=5", nil)
			prep := providers.PreparedRequest{Headers: make(http.Header)}

			err := google.NewNativeClient("test-key", upstream.URL).Passthrough(context.Background(), prep, httptest.NewRecorder(), clientReq)

			require.NoError(t, err)
			assert.Equal(t, tc.wantPath, gotPath)
			assert.Equal(t, "pageSize=5", gotQuery)
		})
	}
}

func TestPassthrough_RedactsQueryCredentialsOnTransportError(t *testing.T) {
	closedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	closedURL := closedServer.URL
	closedServer.Close()

	clientReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent?key=AIzaTransportSecret7&alt=sse", strings.NewReader(`{}`))
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}

	err := google.NewNativeClient("test-key", closedURL).Passthrough(context.Background(), prep, httptest.NewRecorder(), clientReq)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "AIzaTransportSecret7")
	assert.Contains(t, err.Error(), "key=%5BREDACTED%5D")
	assert.Contains(t, err.Error(), "alt=sse")

	var urlErr *url.Error
	require.ErrorAs(t, err, &urlErr)
	assert.NotContains(t, urlErr.URL, "AIzaTransportSecret7")
}

func TestPassthrough_MalformedRedirectDoesNotLeakQueryCredential(t *testing.T) {
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://bad host/callback?key=AIzaRedirectLeak99&alt=sse")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirector.Close()

	clientReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent?key=AIzaInboundLeak88&alt=sse", strings.NewReader(`{}`))
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}

	err := google.NewNativeClient("test-key", redirector.URL).Passthrough(context.Background(), prep, httptest.NewRecorder(), clientReq)
	require.Error(t, err)
	require.ErrorIs(t, err, httputil.ErrRefusedRedirect)
	assert.NotContains(t, err.Error(), "AIzaRedirectLeak99")
	assert.NotContains(t, err.Error(), "AIzaInboundLeak88")
}
