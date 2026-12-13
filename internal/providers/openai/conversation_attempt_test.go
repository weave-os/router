package openai

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proxyStoredConversation(t *testing.T, ctx context.Context, client *Client) error {
	t.Helper()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	prepared := providers.PreparedRequest{
		Body:     []byte(`{"model":"gpt-5","input":"fixture","conversation":{"id":"conv_fixture"}}`),
		Endpoint: providers.EndpointResponses,
	}
	return client.Proxy(ctx, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5"}, prepared, httptest.NewRecorder(), request)
}

func TestConversationOutcomeDialFailureRemainsRetryable(t *testing.T) {
	dialErr := errors.New("fixture dial failure before a connection exists")
	client := NewClient("fixture-only", "http://127.0.0.1")
	client.http = httputil.NewClient(&http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, dialErr
		},
	})
	err := proxyStoredConversation(t, t.Context(), client)
	require.ErrorIs(t, err, dialErr)
	require.NotErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
	require.True(t, providers.IsRetryable(err))
}

func TestConversationOutcomeHTTP2Reset(t *testing.T) {
	for _, afterHeaders := range []bool{false, true} {
		name := "before_headers"
		if afterHeaders {
			name = "after_headers"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, 2, r.ProtoMajor)
				if afterHeaders {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"resp_fixture"`))
					assert.NoError(t, http.NewResponseController(w).Flush())
				}
				panic(http.ErrAbortHandler)
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			client := NewClient("fixture-only", server.URL)
			client.http = httputil.NewClient(server.Client().Transport)
			err := proxyStoredConversation(t, t.Context(), client)
			require.ErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
			require.False(t, providers.IsRetryable(err))
		})
	}
}

func TestConversationOutcomeCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_fixture"`))
		assert.NoError(t, http.NewResponseController(w).Flush())
		cancel()
		<-release
	}))
	defer server.Close()
	defer close(release)
	err := proxyStoredConversation(t, ctx, NewClient("fixture-only", server.URL))
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
}
