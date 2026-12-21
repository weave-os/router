package middleware

import (
	"net/http"
	"net/http/httptest"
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
	request := httptest.NewRequest(http.MethodPost, "/benchmark/"+id+"/v1/messages", nil)
	require.False(t, forwardBenchmark(httptest.NewRecorder(), request, policyregistry.RevisionBinding{URL: "https://proposal-abc---router-worker-internal-test.a.run.app", Audience: "https://other.a.run.app"}))
}
