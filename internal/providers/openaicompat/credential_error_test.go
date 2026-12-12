package openaicompat_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func TestUnavailableCredentialErrorNeverUsesDeploymentKey(t *testing.T) {
	credentialErr := errors.New("synthetic credential unavailable")
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[],"object":"list"}`))
	}))
	defer upstream.Close()

	client := openaicompat.NewClient("synthetic-platform-key", upstream.URL)
	ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{
		CredentialError: credentialErr,
	})
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"synthetic-model"}`),
		Headers:  make(http.Header),
		Endpoint: providers.EndpointChatCompletions,
	}

	require.ErrorIs(t, client.Proxy(
		ctx,
		router.Decision{Model: "synthetic-model"},
		prep,
		httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil),
	), credentialErr)
	require.ErrorIs(t, client.Passthrough(
		ctx,
		prep,
		httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil),
	), credentialErr)
	_, err := client.ListModels(ctx)
	require.ErrorIs(t, err, credentialErr)

	assert.Zero(t, upstreamCalls.Load())
}
