package providers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/google"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/router"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

type adapterCase struct {
	name     string
	client   func(baseURL string) providers.Client
	decision router.Decision
	request  providers.PreparedRequest
	stream   string
}

func adapterCases() []adapterCase {
	chatStream := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
	return []adapterCase{
		{
			name:     "anthropic",
			client:   func(baseURL string) providers.Client { return anthropic.NewClient("synthetic-key", baseURL) },
			decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5"},
			request:  providers.PreparedRequest{Body: []byte(`{"model":"claude-sonnet-4-5","stream":true,"messages":[]}`)},
			stream: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic\"}}\n\n" +
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n",
		},
		{
			name:     "openai responses",
			client:   func(baseURL string) providers.Client { return openai.NewClient("synthetic-key", baseURL) },
			decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5"},
			request:  providers.PreparedRequest{Body: []byte(`{"model":"gpt-5","stream":true}`), Endpoint: providers.EndpointResponses},
			stream:   "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n",
		},
		{
			name:     "openai compatible chat",
			client:   func(baseURL string) providers.Client { return openaicompat.NewClient("synthetic-key", baseURL) },
			decision: router.Decision{Provider: providers.ProviderFireworks, Model: "deepseek/deepseek-v4-pro"},
			request:  providers.PreparedRequest{Body: []byte(`{"model":"deepseek/deepseek-v4-pro","stream":true}`)},
			stream:   chatStream,
		},
		{
			name:     "gemini",
			client:   func(baseURL string) providers.Client { return google.NewNativeClient("synthetic-key", baseURL) },
			decision: router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3-pro-preview"},
			request:  providers.PreparedRequest{Body: []byte(`{"stream":true,"contents":[]}`), Headers: http.Header{translate.GeminiStreamHintHeader: {"true"}}},
			stream:   "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}\n\n",
		},
	}
}

func proxyThroughAdapter(ctx context.Context, t *testing.T, tc adapterCase, status int, body string) (*httptest.ResponseRecorder, error) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()
	request := tc.request
	request.Headers = tc.request.Headers.Clone()
	response := httptest.NewRecorder()
	inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader("{}"))
	return response, tc.client(upstream.URL).Proxy(ctx, tc.decision, request, response, inbound)
}

func TestAdaptersReportCriticalPathWithoutChangingTheStream(t *testing.T) {
	for _, tc := range adapterCases() {
		t.Run(tc.name, func(t *testing.T) {
			untraced, err := proxyThroughAdapter(t.Context(), t, tc, http.StatusOK, tc.stream)
			require.NoError(t, err)
			ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
			traced, err := proxyThroughAdapter(ctx, t, tc, http.StatusOK, tc.stream)
			require.NoError(t, err)
			require.Equal(t, untraced.Body.String(), traced.Body.String())

			summary := path.Summary()
			require.True(t, summary.Dispatched)
			require.True(t, summary.HasOutput)
			for _, stage := range []timing.Stage{timing.Transport, timing.AwaitOutput, timing.Streaming} {
				require.True(t, summary.Observed(stage), stage.String())
			}
			require.False(t, summary.Observed(timing.UpstreamBody))
		})
	}
}

func TestAdaptersReportFailedAttemptsWithoutOutput(t *testing.T) {
	for _, tc := range adapterCases() {
		t.Run(tc.name, func(t *testing.T) {
			ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
			_, err := proxyThroughAdapter(ctx, t, tc, http.StatusServiceUnavailable, `{"error":{"message":"synthetic outage"}}`)
			require.Error(t, err)

			summary := path.Summary()
			require.True(t, summary.Dispatched)
			require.False(t, summary.HasOutput)
			require.True(t, summary.Observed(timing.UpstreamBody))
			require.False(t, summary.Observed(timing.Streaming))
		})
	}
}

type slowHeaderWriter struct {
	*httptest.ResponseRecorder
	delay time.Duration
}

func (w slowHeaderWriter) WriteHeader(status int) {
	time.Sleep(w.delay)
	w.ResponseRecorder.WriteHeader(status)
}

func TestAdaptersTimeOutputWhenReadNotWhenRelayed(t *testing.T) {
	const relayDelay = 250 * time.Millisecond
	tc := adapterCases()[0]
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(tc.stream))
	}))
	defer upstream.Close()
	ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
	inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader("{}"))
	require.NoError(t, tc.client(upstream.URL).Proxy(ctx, tc.decision, tc.request, slowHeaderWriter{httptest.NewRecorder(), relayDelay}, inbound))

	summary := path.Summary()
	require.True(t, summary.HasOutput)
	require.Less(t, summary.Request.Stages[timing.AwaitOutput], relayDelay, "output already read from the provider must not wait for the client side")
	require.GreaterOrEqual(t, summary.Request.Stages[timing.Streaming], relayDelay)
}
