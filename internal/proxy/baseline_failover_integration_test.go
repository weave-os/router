package proxy_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/openaicompat"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// anthropicMessageSSE is a minimal but well-formed Anthropic Messages stream
// (message_start … message_stop) for stubbing the native Anthropic upstream.
const anthropicMessageSSE = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-4-8\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

// TestProxyMessages_OSSOutageFailsOverToBaselineAnthropic: when a cost-routed
// OSS model (deepseek/deepseek-v4.1-flash) fails on every binding, the turn
// re-dispatches the requested model (claude-opus-4-8) on Anthropic instead of
// surfacing "model may not exist" (the Redwood demo double outage).
func TestProxyMessages_OSSOutageFailsOverToBaselineAnthropic(t *testing.T) {
	var (
		mu                     sync.Mutex
		fireworksCount         int
		openRouterCount        int
		anthropicCount         int
		anthropicReceivedModel string
	)

	fail503 := func(counter *int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			*counter++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"provider unavailable"}}`))
		}
	}
	fireworks := httptest.NewServer(fail503(&fireworksCount))
	defer fireworks.Close()
	openrouter := httptest.NewServer(fail503(&openRouterCount))
	defer openrouter.Close()

	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		anthropicCount++
		anthropicReceivedModel = gjson.GetBytes(body, "model").String()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.ReplaceAll(anthropicMessageSSE, `"output_tokens":1}`, `"output_tokens":32000}`)))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer anthropicUpstream.Close()

	store := newFakePinStore()
	// A telemetry sink makes usageRequired() true so the usage extractor runs
	// and recordTurnUsage fires with the served-turn token counts.
	tel := newCaptureTelemetry()
	svc := proxy.WithStrategyPorts(proxy.NewService(

		&fakeRouter{decision: router.Decision{Provider: "fireworks", Model: "deepseek/deepseek-v4.1-flash"}},
		dispatch.NewClients(map[string]providers.Client{
			"fireworks":  openaicompat.NewClient("test-fw-key", fireworks.URL),
			"openrouter": openaicompat.NewClient("test-or-key", openrouter.URL),
			"anthropic":  anthropic.NewClient("test-anthropic-key", anthropicUpstream.URL),
		}),
		nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", tel), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			"fireworks":  {},
			"openrouter": {},
			"anthropic":  {},
		})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	// The caller asked for claude-opus-4-8; the router's cost decision sent it
	// to deepseek. The baseline-failover target is the requested model.
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	err := svc.ProxyMessages(authedCtx("11111111-1111-1111-1111-111111111111"), body, rec, req)
	require.NoError(t, err, "ProxyMessages should succeed via baseline failover to Anthropic")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, fireworksCount, "Fireworks (primary OSS binding) tried once")
	assert.Equal(t, 1, openRouterCount, "OpenRouter (OSS fallback binding) tried once")
	assert.Equal(t, 1, anthropicCount, "Anthropic baseline failover dispatched once")
	assert.Equal(t, "claude-opus-4-8", anthropicReceivedModel, "baseline failover must request the caller's model on Anthropic")

	respBody := rec.Body.String()
	assert.Contains(t, respBody, "event: message_start", "client sees the Anthropic stream start")
	assert.Contains(t, respBody, "event: message_stop", "client sees the Anthropic stream end")
	assert.Equal(t, "anthropic", rec.Header().Get(requestcontext.HeaderRouterProvider), "served provider header reflects the baseline failover")
	// The buffered initial marker is replaced before it becomes visible, so the
	// client sees only the model that produced provider output.
	assert.Equal(t, "claude-opus-4-8", rec.Header().Get(requestcontext.HeaderRouterModel), "x-router-model reflects the baseline model that served")
	assertContextHeaders(t, rec.Header())
	assert.Equal(t, "1000000", rec.Header().Get(requestcontext.HeaderRouterContextWindow))
	telemetryRow := tel.firstRow(t)
	var contextSnapshot turnrecord.ContextSnapshot
	require.NoError(t, json.Unmarshal(telemetryRow.ContextSnapshot, &contextSnapshot))
	assert.Equal(t, "claude-opus-4-8", contextSnapshot.ServedModel)
	initialMarker := strings.Index(respBody, "deepseek/deepseek-v4.1-flash")
	fallbackMarker := strings.Index(respBody, "claude-opus-4-8")
	require.Equal(t, -1, initialMarker, "failed initial decision marker stays hidden")
	require.NotEqual(t, -1, fallbackMarker, "fallback correction names the serving model")

	// The session pin must record the baseline model that actually served, not
	// the cost-routed OSS id — otherwise next-turn switch detection is wrong.
	require.NotEmpty(t, store.usages, "baseline failover must write pin usage")
	assert.Equal(t, "claude-opus-4-8", store.usages[len(store.usages)-1].ServedModel, "pin usage records the served baseline model")
	assert.Equal(t, 32000, store.usages[len(store.usages)-1].OutputTokens)
	assert.False(t, store.usages[len(store.usages)-1].OutputLimitReached, "the healthy final attempt must not be excluded for its output size")
}

func TestProxyMessages_AuthoritativePolicyNeverChangesModelOnFailover(t *testing.T) {
	var (
		mu              sync.Mutex
		fireworksCount  int
		openRouterCount int
		anthropicCount  int
	)
	fail503 := func(counter *int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			*counter++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"provider unavailable"}}`))
		}
	}
	fireworks := httptest.NewServer(fail503(&fireworksCount))
	defer fireworks.Close()
	openrouter := httptest.NewServer(fail503(&openRouterCount))
	defer openrouter.Close()
	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		anthropicCount++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer anthropicUpstream.Close()

	strategy := router.Strategy("authoritative-failover-test")
	policyRouter := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderFireworks,
		Model:    "deepseek/deepseek-v4.1-flash",
		Reason:   "authoritative-test_policy",
		Metadata: &router.RoutingMetadata{
			RouteID:                       "route-authoritative",
			Strategy:                      string(strategy),
			AuthoritativePerTurnSelection: true,
		},
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		nil,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderFireworks:  openaicompat.NewClient("test-fw-key", fireworks.URL),
			providers.ProviderOpenRouter: openaicompat.NewClient("test-or-key", openrouter.URL),
			providers.ProviderAnthropic:  anthropic.NewClient("test-anthropic-key", anthropicUpstream.URL),
		}),
		nil,
		newFakePinStore(),
		false,
		providers.ProviderAnthropic,
		"claude-haiku-4-5",
		newCaptureTelemetry()), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderFireworks:  {},
			providers.ProviderOpenRouter: {},
			providers.ProviderAnthropic:  {},
		}).WithPolicyStrategy(policy.StrategySpec{
		Strategy: strategy,
		Router:   policyRouter,
		Capabilities: policy.Capabilities{
			SchemaVersion:                 policy.SchemaVersionV1,
			AuthoritativePerTurnSelection: true,
		},
	})
	ctx := router.WithStrategy(
		authedCtx("11111111-1111-1111-1111-111111111111"),
		strategy,
	)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	_ = svc.ProxyMessages(ctx, body, rec, req)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, fireworksCount)
	assert.Equal(t, 1, openRouterCount)
	assert.Equal(t, 0, anthropicCount, "authoritative policy must surface failure instead of substituting another model")
}

// TestProxyMessages_ForcedModelUnavailableDoesNotSubstituteAnthropic ensures a
// forced-model request hard-fails instead of silently substituting Anthropic.
func TestProxyMessages_ForcedModelUnavailableDoesNotSubstituteAnthropic(t *testing.T) {
	var anthropicCount int
	var googleCount int
	anthropic := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		anthropicCount++
		w.WriteHeader(http.StatusOK)
	}}
	google := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		googleCount++
		w.WriteHeader(http.StatusOK)
	}}
	svc := makeProxyService(
		router.Decision{
			Provider: providers.ProviderGoogle,
			Model:    "gemini-3.1-pro-preview",
			Reason:   translate.ReasonUserForceModel,
		},
		map[string]providers.Client{
			providers.ProviderAnthropic: anthropic,
			providers.ProviderGoogle:    google,
		},
	).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	err := svc.ProxyMessages(context.Background(), body, rec, req)
	require.Error(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "forced model gemini-3.1-pro-preview unavailable: provider google not configured")
	assert.Equal(t, 0, anthropicCount, "forced model requests must never substitute Anthropic")
	assert.Equal(t, 0, googleCount, "unwired forced provider must not be dispatched")
}

// TestProxyMessages_OSSOutageNoBaselineWhenRequestedModelIsOSS: when the caller
// requested the OSS model directly (baseline == routed model), exhaustion
// surfaces the real upstream error instead of masking it via failover.
func TestProxyMessages_OSSOutageNoBaselineWhenRequestedModelIsOSS(t *testing.T) {
	var anthropicCount int
	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anthropicCount++
		w.WriteHeader(http.StatusOK)
	}))
	defer anthropicUpstream.Close()

	fail := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"down"}}`))
	}
	fireworks := httptest.NewServer(http.HandlerFunc(fail))
	defer fireworks.Close()
	openrouter := httptest.NewServer(http.HandlerFunc(fail))
	defer openrouter.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: "fireworks", Model: "deepseek/deepseek-v4.1-flash"}},
		dispatch.NewClients(map[string]providers.Client{
			"fireworks":  openaicompat.NewClient("k", fireworks.URL),
			"openrouter": openaicompat.NewClient("k", openrouter.URL),
			"anthropic":  anthropic.NewClient("k", anthropicUpstream.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			"fireworks": {}, "openrouter": {}, "anthropic": {},
		}).WithRetrySleep(noRetrySleep)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	// Caller requested the OSS model directly: baseline == routed model.
	body := []byte(`{"model":"deepseek/deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	_ = svc.ProxyMessages(context.Background(), body, rec, req)
	assert.Equal(t, 0, anthropicCount, "baseline failover must not fire when the caller requested the OSS model")
}

// TestProxyMessages_OSSOutageNoBaselineWhenAnthropicExcluded: when Anthropic is
// excluded, baseline failover must not retry against it — the original
// upstream error surfaces instead.
func TestProxyMessages_OSSOutageNoBaselineWhenAnthropicExcluded(t *testing.T) {
	var anthropicCount int
	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anthropicCount++
		w.WriteHeader(http.StatusOK)
	}))
	defer anthropicUpstream.Close()

	fail := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"provider unavailable"}}`))
	}
	fireworks := httptest.NewServer(http.HandlerFunc(fail))
	defer fireworks.Close()
	openrouter := httptest.NewServer(http.HandlerFunc(fail))
	defer openrouter.Close()

	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: "fireworks", Model: "deepseek/deepseek-v4.1-flash"}},
		dispatch.NewClients(map[string]providers.Client{
			"fireworks":  openaicompat.NewClient("k", fireworks.URL),
			"openrouter": openaicompat.NewClient("k", openrouter.URL),
			"anthropic":  anthropic.NewClient("k", anthropicUpstream.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			"fireworks": {}, "openrouter": {}, "anthropic": {},
		}).WithExcludedProvidersOverride([]string{providers.ProviderAnthropic})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	_ = svc.ProxyMessages(context.Background(), body, rec, req)
	assert.Equal(t, 0, anthropicCount, "baseline failover must not hit Anthropic when it is excluded")
	assert.NotEqual(t, providers.ProviderAnthropic, rec.Header().Get(requestcontext.HeaderRouterProvider), "served provider must not be the excluded Anthropic")
}

// TestProxyMessages_FailedBaselineReportsAnthropicProvider: when both the OSS
// bindings and the Anthropic baseline retry fail, telemetry must pair the
// baseline model with the Anthropic provider, not the OSS primary.
func TestProxyMessages_FailedBaselineReportsAnthropicProvider(t *testing.T) {
	fail := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"down"}}`))
	}
	fireworks := httptest.NewServer(http.HandlerFunc(fail))
	defer fireworks.Close()
	openrouter := httptest.NewServer(http.HandlerFunc(fail))
	defer openrouter.Close()
	// The Anthropic baseline retry also fails (503), so winnerIdx stays -1.
	anthropicUpstream := httptest.NewServer(http.HandlerFunc(fail))
	defer anthropicUpstream.Close()

	tel := newCaptureTelemetry()
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: "fireworks", Model: "deepseek/deepseek-v4.1-flash"}},
		dispatch.NewClients(map[string]providers.Client{
			"fireworks":  openaicompat.NewClient("k", fireworks.URL),
			"openrouter": openaicompat.NewClient("k", openrouter.URL),
			"anthropic":  anthropic.NewClient("k", anthropicUpstream.URL),
		}),
		nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", tel), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			"fireworks": {}, "openrouter": {}, "anthropic": {},
		}).WithRetrySleep(noRetrySleep)

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	// A non-nil installation ID gates the telemetry write.
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
	_ = svc.ProxyMessages(ctx, body, rec, req)

	row := tel.firstRow(t)
	assert.Equal(t, "claude-opus-4-8", row.DecisionModel, "telemetry records the baseline model after failover")
	assert.Equal(t, providers.ProviderAnthropic, row.DecisionProvider, "failed-baseline provider must match the baseline model, not the OSS primary")
}

// TestProxyMessages_AuthoritativePolicyFailsOverOnCapabilityRejection verifies
// that a capability rejection rescues via baseline even under authoritative-per-turn policy.
func TestProxyMessages_AuthoritativePolicyFailsOverOnCapabilityRejection(t *testing.T) {
	var (
		mu                     sync.Mutex
		fireworksCount         int
		openRouterCount        int
		anthropicCount         int
		anthropicReceivedModel string
	)
	rejectCapability := func(counter *int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			*counter++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"deepseek-ai/DeepSeek-V4-Pro is not a multimodal model"}}`))
		}
	}
	fireworks := httptest.NewServer(rejectCapability(&fireworksCount))
	defer fireworks.Close()
	openrouter := httptest.NewServer(rejectCapability(&openRouterCount))
	defer openrouter.Close()
	anthropicUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		anthropicCount++
		anthropicReceivedModel = gjson.GetBytes(body, "model").String()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(anthropicMessageSSE))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer anthropicUpstream.Close()

	strategy := router.Strategy("authoritative-capability-test")
	policyRouter := &fakeRouter{decision: router.Decision{
		Provider: providers.ProviderFireworks,
		Model:    "deepseek/deepseek-v4.1-flash",
		Reason:   "authoritative-capability_policy",
		Metadata: &router.RoutingMetadata{
			RouteID:                       "route-capability",
			Strategy:                      string(strategy),
			AuthoritativePerTurnSelection: true,
		},
	}}
	svc := proxy.WithStrategyPorts(proxy.NewService(
		nil,
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderFireworks:  openaicompat.NewClient("test-fw-key", fireworks.URL),
			providers.ProviderOpenRouter: openaicompat.NewClient("test-or-key", openrouter.URL),
			providers.ProviderAnthropic:  anthropic.NewClient("test-anthropic-key", anthropicUpstream.URL),
		}),
		nil, newFakePinStore(), false,
		providers.ProviderAnthropic, "claude-haiku-4-5", newCaptureTelemetry()), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{
			providers.ProviderFireworks:  {},
			providers.ProviderOpenRouter: {},
			providers.ProviderAnthropic:  {},
		}).WithPolicyStrategy(policy.StrategySpec{
		Strategy: strategy,
		Router:   policyRouter,
		Capabilities: policy.Capabilities{
			SchemaVersion:                 policy.SchemaVersionV1,
			AuthoritativePerTurnSelection: true,
		},
	})
	ctx := router.WithStrategy(authedCtx("11111111-1111-1111-1111-111111111111"), strategy)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	body := []byte(`{"model":"claude-opus-4-8","stream":true,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAA"}}]}]}`)

	err := svc.ProxyMessages(ctx, body, rec, req)
	require.NoError(t, err, "the turn must be rescued on the requested Anthropic model")

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, fireworksCount, "routed model tried once")
	assert.Equal(t, 0, openRouterCount,
		"a capability rejection is not provider-specific; a cross-binding hop would fail identically and must not be spent")
	assert.Equal(t, 1, anthropicCount, "rescued on Anthropic despite authoritative-per-turn selection")
	assert.Equal(t, "claude-opus-4-8", anthropicReceivedModel, "rescue targets the model the caller asked for")

	respBody := rec.Body.String()
	assert.Contains(t, respBody, "event: message_stop", "client sees a complete stream, not the provider's 400")
	assert.NotContains(t, respBody, "is not a multimodal model", "the raw provider capability error must not reach the client")
}
