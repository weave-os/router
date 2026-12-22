package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/policyregistry"
)

func TestBenchmarkPathRestrictsForwarding(t *testing.T) {
	id := uuid.NewString()
	require.True(t, benchmarkPath(http.MethodGet, "current", "v1/version"))
	require.True(t, benchmarkPath(http.MethodPost, id, "v1/responses"))
	require.False(t, benchmarkPath(http.MethodPost, "current", "v1/messages"))
	require.False(t, benchmarkPath(http.MethodGet, id, "internal/v1/provider-keys"))
	require.False(t, benchmarkPath(http.MethodPost, id, "v1/../v1/messages"))
	require.False(t, benchmarkPath(http.MethodPost, "bad", "v1/messages"))
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/benchmark/"+id+"/v1/messages", nil)
	require.False(t, forwardBenchmark(httptest.NewRecorder(), request, policyregistry.RevisionBinding{URL: "https://proposal-abc---router-worker-internal-test.a.run.app", Audience: "https://other.a.run.app"}, nil))
}

type benchmarkTransport func(*http.Request) (*http.Response, error)

func (send benchmarkTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return send(r)
}

func TestBenchmarkForwardsToTaggedWorker(t *testing.T) {
	worker := policyregistry.RevisionBinding{
		URL:      "https://proposal-abc---router-worker-internal-test.a.run.app",
		Audience: "https://router-worker-internal-test.a.run.app",
	}
	path := "/benchmark/" + uuid.NewString() + "/v1/messages?beta=true"
	const body = `{"model":"auto","stream":true}`
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer synthetic")
	response := httptest.NewRecorder()
	transport := benchmarkTransport(func(out *http.Request) (*http.Response, error) {
		require.Equal(t, worker.URL+path, out.URL.String())
		require.Equal(t, http.MethodPost, out.Method)
		require.Equal(t, "Bearer synthetic", out.Header.Get("Authorization"))
		require.Equal(t, "1", out.Header.Get("X-Weave-Benchmark-Forwarded"))
		payload, err := io.ReadAll(out.Body)
		require.NoError(t, err)
		require.Equal(t, body, string(payload))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: done\n\n")),
		}, nil
	})
	require.True(t, forwardBenchmark(response, request, worker, transport))
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "data: done\n\n", response.Body.String())
	require.True(t, response.Flushed)
}
