package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry/turnrecord"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
)

func TestContextEstimateHeadersProtocols(t *testing.T) {
	fixtures := []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
		body  string
	}{
		{"anthropic", translate.ParseAnthropic, `{"model":"claude-sonnet-5","max_tokens":16000,"messages":[{"role":"user","content":"inspect the build failure"}]}`},
		{"openai", translate.ParseOpenAI, `{"model":"gpt-5.6-sol","max_tokens":16000,"messages":[{"role":"user","content":"inspect the build failure"}]}`},
		{"gemini", translate.ParseGemini, `{"contents":[{"role":"user","parts":[{"text":"inspect the build failure"}]}],"generationConfig":{"maxOutputTokens":16000}}`},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			env, err := fixture.parse([]byte(fixture.body))
			require.NoError(t, err)
			headers := http.Header{}
			setContextEstimateHeaders(headers, env.ContextOverflowTokenEstimate(), 16000)
			require.Equal(t, "16000", headers.Get(requestcontext.HeaderRouterContextReserve))
			require.Equal(t, "approximate", headers.Get(requestcontext.HeaderRouterContextEstimateKind))
			require.Equal(t, "1", headers.Get(requestcontext.HeaderRouterContextVersion))
			require.NotEmpty(t, headers.Get(requestcontext.HeaderRouterContextEstimate))
			require.NotEqual(t, "0", headers.Get(requestcontext.HeaderRouterContextEstimate))
		})
	}
}

func TestContextSnapshotFreshness(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	snapshot := turnrecord.ContextSnapshot{Version: 1, EstimateKind: turnrecord.ContextEstimateApproximate, EstimateTokens: 72000, ContextWindow: 128000, OutputReserveTokens: 8000, ServedModel: "gpt-5.6-sol", RequestID: "request-test", RequestedAt: now.Add(-time.Minute), RecordedAt: now}
	require.True(t, snapshot.Fresh(now))
	require.False(t, snapshot.Fresh(now.Add(turnrecord.ContextSnapshotTTL+time.Second)))
	require.False(t, snapshot.Fresh(now.Add(-time.Second)))
	snapshot.EstimateKind = "exact"
	require.False(t, snapshot.Fresh(now))
	snapshot.EstimateKind = turnrecord.ContextEstimateApproximate
	snapshot.EstimateTokens = 0
	require.False(t, snapshot.Fresh(now))
	require.Nil(t, turnrecord.ParseContextSnapshot([]byte(`{"version":`)))
}

func TestContextSnapshotUsesFinalServedModel(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	headers := http.Header{}
	setContextEstimateHeaders(headers, 72000, 8000)
	headers.Set(requestcontext.HeaderRouterContextWindow, "1048576")
	headers.Set(requestcontext.HeaderRouterModel, "deepseek/deepseek-v4-pro")
	snapshot := contextSnapshotJSONForDecision(headers, "request-final", "claude-opus-4-8", "claude-opus-4-8", providers.ProviderAnthropic, now, now)
	parsed := turnrecord.ParseContextSnapshot(snapshot)
	require.NotNil(t, parsed)
	require.Equal(t, "claude-opus-4-8", parsed.ServedModel)
	require.Equal(t, 1_000_000, parsed.ContextWindow)
}

func TestContextSnapshotIncludesServedChatDiagnostics(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	env, err := translate.ParseOpenAI([]byte(`{"model":"weave-auto","messages":[{"role":"user","content":"hello"}]}`))
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	setContextEstimateHeaders(recorder.Header(), 72000, 8000)
	turn := &chatFinishedTurn{
		w: recorder, feats: translate.RoutingFeatures{Model: "weave-auto"},
		facts:    requestcontext.RequestFacts{RequestID: "request-test", Client: requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex}},
		decision: router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic},
		env:      env, requestStart: now, proxyStart: now.Add(25 * time.Millisecond), proxyMs: 900,
		finalProvider: providers.ProviderAnthropic, effortServed: dispatch.EffortResolution{Sent: "high"},
	}
	body := []byte(`{"model":"weave-auto","input":"hello","reasoning":{"effort":"high"}}`)
	ctx := withAttemptTrace(context.Background(), body, nil)
	ctx = context.WithValue(ctx, nativeResponsesBodyContextKey{}, body)
	trace := attemptTraceFromContext(ctx)
	trace.BeginAttempt(inference.Target{CatalogID: turn.decision.Model, Provider: turn.finalProvider}, "", now)
	trace.ObserveSent(ctx, []byte(`{"output_config":{"effort":"medium"},"thinking":{"type":"adaptive"}}`), false)
	encoded := chatContextSnapshot(ctx, turn, now.Add(time.Second))
	snapshot := turnrecord.ParseContextSnapshot(encoded)
	require.NotNil(t, snapshot)
	require.Equal(t, &turnrecord.RouteDiagnostics{
		ServedProvider: providers.ProviderAnthropic, RequestedEffort: "high", SentEffort: "medium",
		PreDispatchMs: 25, DispatchMs: 900,
	}, snapshot.Route)

	turn.proxyErr = context.DeadlineExceeded
	failed := turnrecord.ParseContextSnapshot(chatContextSnapshot(ctx, turn, now.Add(time.Second)))
	require.NotNil(t, failed)
	require.NotNil(t, failed.Route, "retain timing for a failed request that reached dispatch")
	require.Equal(t, &turnrecord.RouteDiagnostics{
		AttemptedProvider: providers.ProviderAnthropic, RequestedEffort: "high", SentEffort: "medium",
		PreDispatchMs: 25, DispatchMs: 900,
	}, failed.Route)

	trace.BeginAttempt(inference.Target{CatalogID: "another-model", Provider: turn.finalProvider}, "", now)
	trace.ObserveSent(ctx, []byte(`{"output_config":{"effort":"low"}}`), false)
	require.Nil(t, chatRouteDiagnostics(ctx, turn), "a failed request needs a matching attempt")
	turn.proxyErr = nil
	require.Empty(t, chatRouteDiagnostics(ctx, turn).SentEffort)
}
