package proxy_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
)

const fallbackBandRoster = openModelFlash + "," + openModelKimi + ",gpt-6.2-sol"

func fallbackBandDecision(model, provider, group string, confidence float32) router.Decision {
	decision := hmmRouteDecision(model, confidence)
	decision.Provider = provider
	if group != "" {
		decision.Metadata.PolicyGroup = group
	}
	return decision
}

func newFallbackBandSvc(fr *fakeRouter, store *historyRowPinStore) *proxy.Service {
	clients := map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderDeepInfra: &fakeProvider{},
		providers.ProviderFireworks: &fakeProvider{},
		providers.ProviderOpenAI:    &fakeProvider{},
	}
	return proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(clients), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).WithPiHandoffSecret(routeUsageTestSecret)
}

// runFallbackBandScenario decides openModelFlash with the given band, reports
// usage for the openModelKimi fallback, then asks for a same-price, same-tier
// medium-band upgrade. The warm fallback must survive.
func runFallbackBandScenario(t *testing.T, band string) {
	t.Helper()
	require.Equal(t, catalog.TierFor(openModelKimi), catalog.TierFor("gpt-6.2-sol"), "scenario needs same-tier models")
	require.False(t, hmm.FreshIsMoreExpensive(sessionpin.Pin{Model: openModelKimi}, router.Decision{Model: "gpt-6.2-sol", Provider: providers.ProviderOpenAI}, 9300), "scenario needs a same-price pick")
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: fallbackBandDecision(openModelFlash, providers.ProviderDeepInfra, band, 0.9)}
	svc := newFallbackBandSvc(fr, store)
	ctx, headers := routeDecisionRosterCtx(fallbackBandRoster)

	first, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Equal(t, openModelFlash, first.Model)
	require.NotEmpty(t, first.UsageToken)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
	require.Equal(t, band, store.historyRow().PolicyGroup, "the decided band must reach the history row")

	report := router.RouteUsageReport{Model: openModelKimi, InputTokens: 9300, CacheReadInputTokens: 9000, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	require.True(t, applied)
	row := store.historyRow()
	require.Equal(t, openModelKimi, row.LastServedModel)
	assert.Empty(t, row.PolicyGroup, "the served fallback must not carry the decided model's band")

	fr.decision = fallbackBandDecision("gpt-6.2-sol", providers.ProviderOpenAI, "medium", 0.9)
	second, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, openModelKimi, second.Model, "a same-price, same-tier band bump must not evict the warm fallback model")
}

func TestRecordRouteUsage_FallbackBandDoesNotLeakIntoTheStayPin(t *testing.T) {
	runFallbackBandScenario(t, "low")
}

func TestRecordRouteUsage_NoBandKeepsTheWarmFallbackModel(t *testing.T) {
	runFallbackBandScenario(t, "")
}
