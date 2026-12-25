package anthropic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/timing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxy_RewritesModelAndForwardsAuth(t *testing.T) {
	var (
		gotPath    string
		gotAPIKey  string
		gotVersion string
		gotBody    map[string]any
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		body, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(body, &gotBody))
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("test-key", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	body := []byte(`{"model":"claude-opus-4-7","messages":[{"role":"user","content":"hi"}]}`)
	headers := make(http.Header)
	headers.Set("anthropic-version", "2024-10-22")
	prep := providers.PreparedRequest{Body: body, Headers: headers}

	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	require.NoError(t, err)
	assert.Equal(t, "/v1/messages", gotPath)
	assert.Equal(t, "test-key", gotAPIKey)
	assert.Equal(t, "2024-10-22", gotVersion)
	assert.Equal(t, "claude-opus-4-7", gotBody["model"],
		"Proxy must send body verbatim — model rewriting is the envelope's job")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"id":"msg_1"`)
}

func TestProxy_PassesThroughAnthropicAuthWithoutRouterKey(t *testing.T) {
	var (
		gotAuth      string
		gotAPIKey    string
		gotRouterKey string
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotRouterKey = r.Header.Get("X-Weave-Router-Key")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	clientReq.Header.Set("Authorization", "Bearer anthropic-oauth-token")
	clientReq.Header.Set("X-Weave-Router-Key", "rk_router")

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-opus-4-7","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	require.NoError(t, err)
	assert.Equal(t, "Bearer anthropic-oauth-token", gotAuth)
	assert.Empty(t, gotAPIKey)
	assert.Empty(t, gotRouterKey, "router auth must not be forwarded to Anthropic")
}

func TestProxy_ScrubsRouterKeyFromInboundAuthorizationHeader(t *testing.T) {
	var gotAuth string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	// No deployment key -> passthrough tier; router key must not leak to Anthropic.
	c := anthropic.NewClient("", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	clientReq.Header.Set("Authorization", "Bearer rk_abcdefghijklmnopqrstuvwx")

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-opus-4-7","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	require.NoError(t, err)
	assert.Empty(t, gotAuth, "router-issued key must not be forwarded to Anthropic")
}

func TestProxy_ScrubsRouterKeyFromInboundAuthorizationHeaderCaseInsensitive(t *testing.T) {
	var gotAuth string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	// Lowercased "bearer" prefix must not bypass the scrub guard.
	clientReq.Header.Set("Authorization", "bearer rk_abcdefghijklmnopqrstuvwx")

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-opus-4-7","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	require.NoError(t, err)
	assert.Empty(t, gotAuth, "router-issued key must not be forwarded to Anthropic regardless of Bearer casing")
}

func TestProxy_RouterKeyDoesNotOverrideConfiguredAnthropicKey(t *testing.T) {
	var (
		gotAuth   string
		gotAPIKey string
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("router-anthropic-key", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	clientReq.Header.Set("Authorization", "Bearer anthropic-oauth-token")
	clientReq.Header.Set("x-api-key", "anthropic-api-key")
	clientReq.Header.Set("X-Weave-Router-Key", "rk_router")

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-opus-4-7","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	require.NoError(t, err)
	assert.Empty(t, gotAuth, "configured router Anthropic key should own upstream auth")
	assert.Equal(t, "router-anthropic-key", gotAPIKey)
}

func TestProxy_SubscriptionOAuthCredentialUsesBearerAndBetaHeader(t *testing.T) {
	var (
		gotAuth   string
		gotAPIKey string
		gotBeta   string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotBeta = r.Header.Get("anthropic-beta")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	// Deployment key is configured, but a resolved subscription OAuth credential
	// must win and authenticate via Bearer — never x-api-key.
	c := anthropic.NewClient("deployment-key", upstream.URL)
	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{},
		&requestcontext.Credentials{APIKey: []byte("sk-ant-oat01-subscription-token"), Source: "subscription", OAuth: true})
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	// Pre-seed a model-capability-filtered beta token to prove it is preserved,
	// not clobbered, when the oauth flag is merged in.
	headers := make(http.Header)
	headers.Set("anthropic-beta", "fine-grained-tool-streaming-2025-05-14")
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: headers}

	err := c.Proxy(ctx, router.Decision{Model: "claude-opus-4-8"}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "Bearer sk-ant-oat01-subscription-token", gotAuth)
	assert.Empty(t, gotAPIKey, "a subscription OAuth credential must NOT send x-api-key (would 401)")
	assert.Contains(t, gotBeta, "oauth-2025-04-20", "subscription tokens require the oauth beta flag on /v1/messages")
	assert.Contains(t, gotBeta, "fine-grained-tool-streaming-2025-05-14",
		"merging the oauth flag must preserve the model-capability-filtered beta tokens")
}

func TestProxy_NonOAuthCredentialUsesAPIKey(t *testing.T) {
	var (
		gotAuth   string
		gotAPIKey string
		gotBeta   string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotBeta = r.Header.Get("anthropic-beta")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("deployment-key", upstream.URL)
	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{},
		&requestcontext.Credentials{APIKey: []byte("sk-ant-api-byok"), Source: "byok"})
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}

	err := c.Proxy(ctx, router.Decision{Model: "claude-opus-4-8"}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "sk-ant-api-byok", gotAPIKey)
	assert.Empty(t, gotAuth, "a non-OAuth credential authenticates via x-api-key, not Authorization")
	assert.NotContains(t, gotBeta, "oauth-2025-04-20", "ordinary API keys must not claim the OAuth beta")
}

func TestProxy_DoesNotForwardRouterKeyAsXAPIKey(t *testing.T) {
	for _, inboundKey := range []string{"rk_test-router-key", "ra_test-analytics-key", "rs_test-session-token"} {
		var gotAPIKey, gotAuth string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAPIKey = r.Header.Get("x-api-key")
			gotAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"msg_1"}`))
		}))
		c := anthropic.NewClient("", upstream.URL)
		clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
		clientReq.Header.Set("x-api-key", inboundKey)
		prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}

		err := c.Proxy(context.Background(), router.Decision{Model: "claude-opus-4-8"}, prep, httptest.NewRecorder(), clientReq)
		upstream.Close()
		require.NoError(t, err)
		assert.Empty(t, gotAPIKey, "router/analytics/session tokens must never be forwarded upstream as x-api-key: %s", inboundKey)
		assert.Empty(t, gotAuth)
	}
}

func TestRefusesUnresolvedInboundSubscriptionBearerOnEveryEntryPoint(t *testing.T) {
	for _, entryPoint := range []string{"proxy", "passthrough"} {
		for _, authorization := range []string{"Bearer sk-ant-oat01-subscription-token", "bearer sk-ant-oat01-subscription-token"} {
			t.Run(entryPoint+"/"+authorization[:6], func(t *testing.T) {
				upstreamCalls := 0
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					upstreamCalls++
					w.WriteHeader(http.StatusOK)
				}))
				defer upstream.Close()
				c := anthropic.NewClient("", upstream.URL)
				clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(""))
				clientReq.Header.Set("Authorization", authorization)
				prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
				var err error
				if entryPoint == "proxy" {
					err = c.Proxy(context.Background(), router.Decision{Model: "claude-opus-4-8"}, prep, httptest.NewRecorder(), clientReq)
				} else {
					err = c.Passthrough(context.Background(), prep, httptest.NewRecorder(), clientReq)
				}
				require.Error(t, err)
				assert.Zero(t, upstreamCalls, "an unresolved inbound subscription bearer must never reach the upstream")
			})
		}
	}
}

func TestProxy_DeploymentKeyOutranksInboundSubscriptionBearerAndDropsBeta(t *testing.T) {
	var (
		gotAuth   string
		gotAPIKey string
		gotBeta   string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotBeta = r.Header.Get("anthropic-beta")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	// A suppressed (exhausted) subscription leaves an explicit nil credential on
	// ctx while Claude Code keeps its own sk-ant-oat bearer on the inbound
	// Authorization. setAuth authenticates with the deployment key here, so the
	// oauth beta must NOT ride along — Anthropic rejects it on x-api-key auth.
	c := anthropic.NewClient("deployment-key", upstream.URL)
	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, (*requestcontext.Credentials)(nil))
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	clientReq.Header.Set("Authorization", "Bearer sk-ant-oat01-subscription-token")
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}

	err := c.Proxy(ctx, router.Decision{Model: "claude-opus-4-8"}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "deployment-key", gotAPIKey, "the deployment key outranks the inbound bearer")
	assert.Empty(t, gotAuth, "the inbound subscription bearer must not be forwarded when a deployment key is configured")
	assert.NotContains(t, gotBeta, "oauth-2025-04-20",
		"an x-api-key-authenticated call must not claim the OAuth-only beta")
}

func TestPassthrough_DeploymentKeyOutranksInboundSubscriptionBearerAndDropsBeta(t *testing.T) {
	var (
		gotAuth   string
		gotAPIKey string
		gotBeta   string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotBeta = r.Header.Get("anthropic-beta")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"input_tokens":1}`))
	}))
	defer upstream.Close()

	// PassthroughToNamedProvider never resolves credentials, so ctx carries none
	// and /v1/messages/count_tokens hits the same deployment-key branch.
	c := anthropic.NewClient("deployment-key", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(""))
	clientReq.Header.Set("Authorization", "Bearer sk-ant-oat01-subscription-token")
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}

	err := c.Passthrough(context.Background(), prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "deployment-key", gotAPIKey, "the deployment key outranks the inbound bearer")
	assert.Empty(t, gotAuth, "the inbound subscription bearer must not be forwarded when a deployment key is configured")
	assert.NotContains(t, gotBeta, "oauth-2025-04-20",
		"an x-api-key-authenticated passthrough must not claim the OAuth-only beta")
}

func TestProxy_BuffersUpstream4xx(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Custom-Upstream", "abc")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"adaptive thinking is not supported on this model"}}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	var buffered *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &buffered,
		"non-2xx upstream responses must be buffered so proxy.Service can discard marker Prelude bytes and retry or flush cleanly")
	assert.Equal(t, http.StatusBadRequest, buffered.Status)
	assert.Equal(t, "abc", buffered.Headers.Get("X-Custom-Upstream"))
	assert.Contains(t, string(buffered.Body), "adaptive thinking is not supported")
	assert.Empty(t, rec.Body.String(), "buffered upstream errors must not write through the response writer")
}

func TestProxy_ClassifiesRejectionOfAPreparedField(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: Input should be a valid integer"}}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x","max_tokens":"lots"}`), Headers: make(http.Header)}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, httptest.NewRecorder(), clientReq)

	assert.Equal(t, "max_tokens", providers.UpstreamRejectedField(err))
	assert.False(t, providers.IsUpstreamCredentialRefusal(err))
}

func TestProxy_BuffersRetryable429(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	var buffered *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &buffered)
	assert.Equal(t, http.StatusTooManyRequests, buffered.Status)
	assert.True(t, providers.IsRetryable(err), "buffered 429 must remain eligible for clean pre-commit retry")
	assert.Empty(t, rec.Body.String(), "retryable upstream errors must not commit response bytes")
}

func TestProxy_BuffersHTTP200SSEOverloadBeforeCommit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x","stream":true}`), Headers: make(http.Header)}

	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	var buffered *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &buffered)
	assert.Equal(t, 529, buffered.Status)
	assert.True(t, providers.IsRetryable(err))
	assert.Empty(t, rec.Body.String(), "the HTTP 200 error event must remain pre-commit so dispatch can retry")
}

func TestProxy_StripsDynamicHopByHopHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "Keep-Alive, X-Internal-Trace")
		w.Header().Set("X-Internal-Trace", "abc123")
		w.Header().Set("X-Public-Header", "ok")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
	err := c.Proxy(context.Background(), router.Decision{Model: "m"}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Empty(t, rec.Header().Get("X-Internal-Trace"), "headers named in upstream Connection list must be stripped")
	assert.Empty(t, rec.Header().Get("Keep-Alive"), "static hop-by-hop headers must remain stripped")
	assert.Equal(t, "ok", rec.Header().Get("X-Public-Header"))
}

type flushSpyWriter struct {
	*httptest.ResponseRecorder
	flushes int
}

func (f *flushSpyWriter) Flush() { f.flushes++; f.ResponseRecorder.Flush() }

func TestProxy_StreamsAndFlushes(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		assert.True(t, ok)
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte("event: ping\ndata: {}\n\n"))
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	rec := &flushSpyWriter{ResponseRecorder: httptest.NewRecorder()}
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-haiku-4-5"}, prep, rec, clientReq)

	require.NoError(t, err)
	assert.GreaterOrEqual(t, rec.flushes, 1, "Proxy must flush at least once mid-stream")
	assert.Equal(t, "text/event-stream", rec.Header().Get("content-type"))
}

func TestProxy_StampsTimingMilestones(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: message_start\ndata: {}\n\n"))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	ctx, tm := timing.WithTiming(context.Background())
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
	err := c.Proxy(ctx, router.Decision{Model: "m"}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.NotZero(t, tm.UpstreamRequestNanos.Load(), "UpstreamRequestNanos must be stamped before http.Do")
	assert.NotZero(t, tm.UpstreamHeadersNanos.Load(), "UpstreamHeadersNanos must be stamped after http.Do returns")
	assert.NotZero(t, tm.UpstreamFirstByteNanos.Load(), "UpstreamFirstByteNanos must be stamped on first body byte")
	assert.NotZero(t, tm.UpstreamEOFNanos.Load(), "UpstreamEOFNanos must be stamped on EOF")
	assert.LessOrEqual(t, tm.UpstreamRequestNanos.Load(), tm.UpstreamHeadersNanos.Load())
	assert.LessOrEqual(t, tm.UpstreamHeadersNanos.Load(), tm.UpstreamFirstByteNanos.Load())
	assert.LessOrEqual(t, tm.UpstreamFirstByteNanos.Load(), tm.UpstreamEOFNanos.Load())
}

func TestProxy_StampsTimingOnError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("k", upstream.URL)
	ctx, tm := timing.WithTiming(context.Background())
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}
	_ = c.Proxy(ctx, router.Decision{Model: "m"}, prep, rec, clientReq)

	assert.NotZero(t, tm.UpstreamRequestNanos.Load(), "must stamp UpstreamRequestNanos even on error path")
	assert.NotZero(t, tm.UpstreamHeadersNanos.Load(), "must stamp UpstreamHeadersNanos even on error path")
	assert.NotZero(t, tm.UpstreamFirstByteNanos.Load(), "must stamp UpstreamFirstByteNanos on error body read")
	assert.NotZero(t, tm.UpstreamEOFNanos.Load(), "must stamp UpstreamEOFNanos after error body is drained")
}

func TestProxy_RewritesModelForAliasedBYOKEndpoint(t *testing.T) {
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(body, &gotBody))
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:       []byte("gateway-token"),
		ModelAliases: map[string]string{"claude-fable-5": "internal.claude-fable-5"},
	})
	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-fable-5","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}

	err := anthropic.NewClient("test-key", upstream.URL).Proxy(
		ctx,
		router.Decision{Model: "claude-fable-5"},
		prep,
		httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader("")),
	)

	require.NoError(t, err)
	assert.Equal(t, "internal.claude-fable-5", gotBody["model"],
		"an endpoint publishing its own model names 404s on the catalog id, so the alias must reach the wire")
}

func TestProxy_ForwardsConfiguredIdentityHeader(t *testing.T) {
	var gotIdentity string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIdentity = r.Header.Get("X-Caller-Identity")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:               []byte("gateway-token"),
		IdentityHeader:       "X-Caller-Identity",
		IdentityHeaderFormat: auth.IdentityFormatEmail,
	})
	ctx = context.WithValue(ctx, requestcontext.ClientIdentityContextKey{}, requestcontext.ClientIdentity{Email: "engineer@example.com"})

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-fable-5","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := anthropic.NewClient("test-key", upstream.URL).Proxy(
		ctx,
		router.Decision{Model: "claude-fable-5"},
		prep,
		httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader("")),
	)

	require.NoError(t, err)
	assert.Equal(t, "engineer@example.com", gotIdentity,
		"an endpoint authenticating the service, not the person, can only attribute spend from this header")
}

func TestProxy_ForwardsClientUserAgent(t *testing.T) {
	var gotUA string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	clientReq.Header.Set("User-Agent", "claude-cli/2.1.283 (external, cli)")
	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-fable-5","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := anthropic.NewClient("test-key", upstream.URL).Proxy(
		context.Background(), router.Decision{Model: "claude-fable-5"}, prep, httptest.NewRecorder(), clientReq)

	require.NoError(t, err)
	assert.Equal(t, "claude-cli/2.1.283 (external, cli)", gotUA,
		"gateways that special-case the calling client only see it through the User-Agent")
}

func TestPassthrough_ForwardsClientUserAgent(t *testing.T) {
	var gotUA string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"input_tokens":1}`))
	}))
	defer upstream.Close()

	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{}`))
	clientReq.Header.Set("User-Agent", "claude-cli/2.1.283 (external, cli)")
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}

	err := anthropic.NewClient("test-key", upstream.URL).Passthrough(context.Background(), prep, httptest.NewRecorder(), clientReq)

	require.NoError(t, err)
	assert.Equal(t, "claude-cli/2.1.283 (external, cli)", gotUA)
}

func TestProxy_ConfiguredUserAgentWinsOverClient(t *testing.T) {
	var gotUA string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	clientReq.Header.Set("User-Agent", "claude-cli/2.1.283 (external, cli)")
	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-fable-5","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	c := anthropic.NewClient("test-key", upstream.URL).WithDefaultHeaders(http.Header{"User-Agent": {"configured-agent/1"}})
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-fable-5"}, prep, httptest.NewRecorder(), clientReq)

	require.NoError(t, err)
	assert.Equal(t, "configured-agent/1", gotUA)
}

func TestPassthrough_RelaysNothingFromARefusedRedirect(t *testing.T) {
	var redirectTargetCalls int
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetCalls++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"internal"}`))
	}))
	defer redirectTarget.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
	}))
	defer upstream.Close()

	c := anthropic.NewClient("deployment-key", upstream.URL)
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/models", nil)
	prep := providers.PreparedRequest{Headers: make(http.Header)}

	err := c.Passthrough(context.Background(), prep, rec, clientReq)

	require.Error(t, err, "a refused redirect is a dispatch failure, not a response to relay")
	assert.Equal(t, 0, redirectTargetCalls, "the redirect target must never be contacted")
	assert.Empty(t, rec.Header().Get("Location"), "the unconfigured host must not reach the caller")
	assert.Empty(t, rec.Body.String(), "no redirect body reaches the caller")
}

func TestPassthrough_ErrorStatusLogsThroughContextLogger(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error"}}`))
	}))
	defer upstream.Close()

	var logs bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)).With("request_id", "req-bound"))
	clientReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{}`))
	prep := providers.PreparedRequest{Body: []byte(`{}`), Headers: make(http.Header)}

	err := anthropic.NewClient("test-key", upstream.URL).Passthrough(ctx, prep, httptest.NewRecorder(), clientReq)

	var statusErr *providers.UpstreamStatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Contains(t, logs.String(), `"request_id":"req-bound"`)
	assert.Contains(t, logs.String(), `"status":400`)
}

func TestPassthrough_RejectsTraversalAndInjectedPaths(t *testing.T) {
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	c := anthropic.NewClient("test-key", upstream.URL)
	prep := providers.PreparedRequest{Headers: make(http.Header)}

	cases := []struct {
		name    string
		path    string
		rawPath string
	}{
		{name: "dot-dot traversal", path: "/v1/models/../../v1/messages/batches"},
		{name: "trailing dot-dot", path: "/v1/models/.."},
		{name: "encoded slash in raw path", path: "/v1/models/a/b", rawPath: "/v1/models/a%2Fb"},
		{name: "query injection in path", path: "/v1/models/?limit=1000"},
		{name: "fragment injection in path", path: "/v1/models/claude#frag"},
		{name: "backslash in path", path: `/v1/models/claude\sonnet`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/models", nil)
			clientReq.URL.Path = tc.path
			clientReq.URL.RawPath = tc.rawPath

			rec := httptest.NewRecorder()
			err := c.Passthrough(context.Background(), prep, rec, clientReq)

			require.Error(t, err)
			assert.Equal(t, 0, upstreamCalls, "rejected path must not issue an upstream HTTP request")
		})
	}
}

func TestPassthrough_PreservesEncodedBaseURLPrefix(t *testing.T) {
	for _, prefix := range []string{"/tenant%2F1", "/tenant%2F"} {
		t.Run(prefix, func(t *testing.T) {
			var gotEscapedPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotEscapedPath = r.URL.EscapedPath()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"claude-sonnet-4-6"}`))
			}))
			defer upstream.Close()

			c := anthropic.NewClient("test-key", upstream.URL+prefix)
			clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/models/claude-sonnet-4-6", nil)
			prep := providers.PreparedRequest{Headers: make(http.Header)}

			err := c.Passthrough(context.Background(), prep, httptest.NewRecorder(), clientReq)

			require.NoError(t, err)
			assert.Equal(t, prefix+"/v1/models/claude-sonnet-4-6", gotEscapedPath)
		})
	}
}

func TestProxy_BYOKModelAliasOverridesCatalogModelIDMap(t *testing.T) {
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.NoError(t, json.Unmarshal(body, &gotBody))
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	c := anthropic.NewClient("deployment-key", upstream.URL).WithModelIDMap(map[string]string{"z-ai/glm-5.2": "GLM-5.2"})
	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:       []byte("gateway-token"),
		ModelAliases: map[string]string{"z-ai/glm-5.2": "customer-glm"},
	})
	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"z-ai/glm-5.2","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}

	err := c.Proxy(ctx, router.Decision{Model: "z-ai/glm-5.2"}, prep, httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader("")))

	require.NoError(t, err)
	assert.Equal(t, "customer-glm", gotBody["model"], "the BYOK endpoint alias must override the deployment catalog mapping")
}

func TestProxy_ObservesUnifiedLimitHeadersOnRateLimitedResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("anthropic-ratelimit-unified-status", "rejected")
		w.Header().Set("anthropic-ratelimit-unified-reset", "1794770000")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`))
	}))
	defer upstream.Close()

	var observed http.Header
	ctx := providers.WithUpstreamHeaderObserver(context.Background(), func(_ context.Context, h http.Header) { observed = h.Clone() })
	prep := providers.PreparedRequest{Body: []byte(`{"model":"x"}`), Headers: make(http.Header)}

	err := anthropic.NewClient("k", upstream.URL).Proxy(ctx, router.Decision{Model: "claude-haiku-4-5"}, prep, httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader("")))

	var buffered *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &buffered)
	require.NotNil(t, observed, "a 429 carries the headroom signal the usage observer needs most")
	assert.Equal(t, "rejected", observed.Get("anthropic-ratelimit-unified-status"))
	assert.Equal(t, "1794770000", observed.Get("anthropic-ratelimit-unified-reset"))
}

func TestProxy_UpstreamGatewayInnerCallCarriesNoEmail(t *testing.T) {
	var gotHeaders http.Header
	var gotBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1"}`))
	}))
	defer upstream.Close()

	inbound := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	inbound.Header.Set("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	inbound.Header.Set("X-Gateway-Baggage", "team=infra")
	inbound.Header.Set("X-Weave-User-Email", "engineer@example.com")
	ctx := context.WithValue(t.Context(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:                 []byte("gateway-token"),
		IdentityHeader:         "X-Caller-Identity",
		IdentityHeaderFormat:   auth.IdentityFormatEmail,
		BaggageHeader:          "X-Gateway-Baggage",
		ForwardedClientHeaders: []string{"traceparent"},
	})
	ctx = requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{Asserted: "signed-session"}, inbound.Header)
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{Email: "engineer@example.com", DisplayName: "Engineer"})

	prep := providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-fable-5","messages":[{"role":"user","content":"hi"}]}`),
		Headers: make(http.Header),
	}
	err := anthropic.NewClient("test-key", upstream.URL).Proxy(ctx, router.Decision{Model: "claude-fable-5"}, prep, httptest.NewRecorder(), inbound)

	require.NoError(t, err)
	for name, values := range gotHeaders {
		for _, v := range values {
			assert.NotContains(t, strings.ToLower(v), "engineer@example.com", "inner-call header %s must not carry the end user", name)
		}
	}
	assert.NotContains(t, string(gotBody), "engineer@example.com")
	assert.Empty(t, gotHeaders.Get("X-Caller-Identity"))
	assert.Empty(t, gotHeaders.Get("X-Gateway-Baggage"), "nothing is merged into baggage in gateway mode")
	assert.Equal(t, inbound.Header.Get("traceparent"), gotHeaders.Get("traceparent"), "correlation still crosses the hop")
	assert.Equal(t, "1", gotHeaders.Get(requestcontext.UpstreamGatewayHopHeader))
}
