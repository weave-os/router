package proxy

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability/otel"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

type fixedAnthropicRouter struct {
	model string
}

func (r fixedAnthropicRouter) Route(_ context.Context, _ router.Request) (router.Decision, error) {
	return router.Decision{Model: r.model, Provider: providers.ProviderAnthropic}, nil
}

type spentSubStubProvider struct {
	name     string
	calls    int
	sawCreds *requestcontext.Credentials
}

func (p *spentSubStubProvider) Name() string { return p.name }

func (p *spentSubStubProvider) Proxy(ctx context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	p.calls++
	p.sawCreds = credentials.CredentialsFromContext(ctx)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if p.name == providers.ProviderConcentrate {
		_, _ = w.Write([]byte(`{"id":"chat_1","object":"chat.completion","model":"gpt-5.6-sol","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
		return nil
	}
	_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`))
	return nil
}

func (p *spentSubStubProvider) Passthrough(ctx context.Context, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	return p.Proxy(ctx, router.Decision{}, prep, w, r)
}

func TestSpentClaudeSubscriptionPrefersCustomerBYOKOverDeploymentKey(t *testing.T) {
	anthro := &spentSubStubProvider{name: providers.ProviderAnthropic}
	concAnthro := &spentSubStubProvider{name: providers.ProviderConcentrateAnthropic}

	obs := usage.NewObserver([]byte("synthetic-salt"), time.Hour, time.Now)
	spentToken := "sk-ant-oat01-synthetic-spent-claude-token"
	obs.RecordRejected(obs.Key([]byte(spentToken)), time.Now().Add(time.Hour))

	svc := withHMMPorts(NewService(
		fixedAnthropicRouter{model: "claude-haiku-4-5"},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderAnthropic:            anthro,
			providers.ProviderConcentrateAnthropic: concAnthro,
		}),
		byokDecisionEmitter(t, providers.ProviderConcentrateAnthropic, "claude-haiku-4-5"), nil, false, "", "", nil,
	))
	svc.credentials.UsageObserver = obs

	body := []byte(`{"model":"weave-auto","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+spentToken)

	ctx := req.Context()
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, uuid.New())
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderConcentrateAnthropic, Plaintext: []byte("sk-byok-conc-anthro-synthetic")},
	})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	if err := svc.ProxyMessages(ctx, body, rec, req); err != nil {
		t.Fatalf("ProxyMessages failed: %v", err)
	}
	if concAnthro.calls != 1 || anthro.calls != 0 {
		t.Fatalf("dispatched anthropic=%d concentrate_anthropic=%d; want concentrate_anthropic=1 (customer BYOK) before anthropic=0 (deployment)",
			anthro.calls, concAnthro.calls)
	}
	if concAnthro.sawCreds == nil || concAnthro.sawCreds.Source != requestcontext.SourceBYOK {
		t.Fatalf("concentrate_anthropic saw creds=%+v, want SourceBYOK", concAnthro.sawCreds)
	}
}

func byokDecisionEmitter(t *testing.T, provider, model string) *otel.Emitter {
	t.Helper()
	collector := newBypassSpanCollector(t)
	emitter, err := otel.NewEmitter(otel.EmitterConfig{
		Endpoint: collector.srv.URL, Workers: 1, QueueSize: 100, BatchSize: 1, FlushInterval: 10 * time.Millisecond,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, emitter.Shutdown(context.Background()))
		collector.mu.Lock()
		defer collector.mu.Unlock()
		spans := collector.byName["router.decision"]
		require.Len(t, spans, 1)
		span := spans[0]
		require.Equal(t, provider, spanStr(t, span, "decision.provider"))
		pricing, ok := servedPricing(provider, model, false)
		require.True(t, ok)
		require.InDelta(t, pricing.InputUSDPer1M, spanFloat(t, span, "catalog.actual_input_per_1m"), 1e-9)
		require.InDelta(t, pricing.OutputUSDPer1M, spanFloat(t, span, "catalog.actual_output_per_1m"), 1e-9)
	})
	return emitter
}

func TestSpentCodexSubscriptionRecordsCustomerBYOKDecision(t *testing.T) {
	const model = "gpt-5.6-sol"
	openAI := &spentSubStubProvider{name: providers.ProviderOpenAI}
	concentrate := &spentSubStubProvider{name: providers.ProviderConcentrate}
	svc := withHMMPorts(NewService(
		staticRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: model}},
		dispatch.NewClients(map[string]providers.Client{
			providers.ProviderOpenAI: openAI, providers.ProviderConcentrate: concentrate,
		}),
		byokDecisionEmitter(t, providers.ProviderConcentrate, model), nil, false, "", "", nil,
	))
	obs := usage.NewObserver([]byte("synthetic-salt"), time.Hour, time.Now)
	obs.RecordRejected(obs.Key([]byte(codexTestToken)), time.Now().Add(time.Hour))
	svc.credentials.UsageObserver = obs

	ctx := context.WithValue(t.Context(), requestcontext.InstallationIDContextKey{}, uuid.New())
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderConcentrate, Plaintext: []byte("synthetic")},
	})
	body := `{"model":"weave-auto","messages":[{"role":"user","content":"hello"}]}`
	req := codexSubHTTPRequest(ctx, "/v1/chat/completions", body)
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, []byte(body), httptest.NewRecorder(), req))
	require.Equal(t, 1, concentrate.calls)
	require.Zero(t, openAI.calls)
	require.NotNil(t, concentrate.sawCreds)
	require.Equal(t, requestcontext.SourceBYOK, concentrate.sawCreds.Source)
}
