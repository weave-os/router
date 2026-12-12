package google_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/google"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func TestUnavailableCredentialErrorNeverUsesDeploymentKey(t *testing.T) {
	credentialErr := errors.New("synthetic credential unavailable")

	for _, oauth := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "cloud_code"}[oauth], func(t *testing.T) {
			var upstreamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstreamCalls.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer upstream.Close()

			client := google.NewNativeClient("synthetic-platform-key", upstream.URL).
				WithCloudCodeBaseURL(upstream.URL)
			ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{
				OAuth:           oauth,
				CredentialError: credentialErr,
			})
			prep := providers.PreparedRequest{
				Body:    []byte(`{"model":"synthetic-model"}`),
				Headers: make(http.Header),
			}

			require.ErrorIs(t, client.Proxy(
				ctx,
				router.Decision{Model: "synthetic-model"},
				prep,
				httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/synthetic-model:generateContent", nil),
			), credentialErr)
			require.ErrorIs(t, client.Passthrough(
				ctx,
				prep,
				httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/synthetic-model:generateContent", nil),
			), credentialErr)
			assert.Zero(t, upstreamCalls.Load())
		})
	}
}

func TestEmptyCredentialAPIKeyNeverFallsBackToDeploymentKey(t *testing.T) {
	var (
		mu        sync.Mutex
		gotAPIKey string
		gotAuth   string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAPIKey = r.Header.Get("x-goog-api-key")
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[]}`))
	}))
	defer upstream.Close()

	client := google.NewNativeClient("synthetic-platform-key", upstream.URL).
		WithCloudCodeBaseURL(upstream.URL)
	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"synthetic-model"}`),
		Headers: make(http.Header),
	}

	for _, oauth := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "cloud_code"}[oauth], func(t *testing.T) {
			ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{OAuth: oauth})

			require.NoError(t, client.Proxy(
				ctx,
				router.Decision{Model: "synthetic-model"},
				prep,
				httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/synthetic-model:generateContent", nil),
			))
			mu.Lock()
			proxyAPIKey, proxyAuth := gotAPIKey, gotAuth
			mu.Unlock()
			assert.Empty(t, proxyAPIKey, "Proxy must never fall back to the deployment platform key")
			if oauth {
				assert.NotContains(t, proxyAuth, "synthetic-platform-key", "cloud code must not send the deployment platform key as a bearer token")
				assert.Equal(t, "Bearer", strings.TrimSpace(proxyAuth), "cloud code must not send a non-empty bearer token")
			} else {
				assert.Empty(t, proxyAuth, "native Gemini must not send an Authorization header for empty customer credentials")
			}

			require.NoError(t, client.Passthrough(
				ctx,
				prep,
				httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/synthetic-model:generateContent", nil),
			))
			mu.Lock()
			passthroughAPIKey, passthroughAuth := gotAPIKey, gotAuth
			mu.Unlock()
			assert.Empty(t, passthroughAPIKey, "Passthrough must never fall back to the deployment platform key")
			assert.Empty(t, passthroughAuth, "Passthrough must not send an Authorization header for empty customer credentials")
		})
	}
}
