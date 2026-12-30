package proxy_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/sessionpin"
)

const (
	openModelFlash = "z-ai/glm-5.3-flash"
	openModelKimi  = "moonshotai/kimi-k3.1"

	claudeRouteDecisionModels = "claude-opus-5-5,claude-sonnet-5-5,claude-haiku-5-5"
)

const routeDecisionWebSearchBody = `{
	"model":"weave-auto",
	"tools":[{"type":"web_search_20250305","name":"web_search"}],
	"messages":[{"role":"user","content":"summarize the latest release notes"}]
}`

func routeDecisionRosterCtx(routeModels string) (context.Context, http.Header) {
	headers := http.Header{}
	headers.Set(requestcontext.ClaudeCodeSessionHeader, "route-decision-roster-session")
	overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}
	if routeModels != "" {
		overrides.Strings[flags.KeyRouteDecisionModels] = routeModels
	}
	return flags.WithOverrides(authedCtx(uuid.New().String()), overrides), headers
}

func openModelRouteDecision(model string, confidence float32) router.Decision {
	decision := hmmRouteDecision(model, confidence)
	decision.Provider = providers.ProviderDeepInfra
	return decision
}

func newOpenModelRouteDecisionSvc(fr *fakeRouter, store sessionpin.Store) *proxy.Service {
	clients := map[string]providers.Client{
		providers.ProviderAnthropic: &fakeProvider{},
		providers.ProviderDeepInfra: &fakeProvider{},
		providers.ProviderFireworks: &fakeProvider{},
	}
	return proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(clients), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts())
}

func TestRouteAnthropicRequest_CompactWithoutAnOverrideRoutesAnOpenModel(t *testing.T) {
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx("")

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, openModelFlash, decision.Model)
	assert.Subset(t, decision.DecisionModels, []string{"claude-opus-5-5", openModelKimi, openModelFlash})
	assert.IsNonDecreasing(t, decision.DecisionModels)
	require.NotNil(t, fr.capturedReq)
	assert.Contains(t, fr.capturedReq.Candidates.AllowedModels, openModelFlash)
	assert.Contains(t, fr.capturedReq.Candidates.AllowedModels, "claude-opus-5-5")
}

func TestRouteAnthropicRequest_CompactWithoutAnOverrideKeepsTheInstallationAllowlist(t *testing.T) {
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx("")
	ctx = context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, []string{openModelFlash, "claude-sonnet-5-5"})

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, openModelFlash, decision.Model)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{openModelFlash: {}, "claude-sonnet-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestRouteAnthropicRequest_CompactExplicitClaudeListKeepsOnlyTheClaudeModels(t *testing.T) {
	fr := &fakeRouter{decision: hmmRouteDecision("claude-sonnet-5-5", 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx(claudeRouteDecisionModels)

	_, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{"claude-opus-5-5": {}, "claude-sonnet-5-5": {}, "claude-haiku-5-5": {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestCompactRouteHeaderOnlyModelsRespectBothAllowlists(t *testing.T) {
	const base, headerSonnet, headerOpus = "claude-haiku-5-5", "claude-sonnet-5-6", "claude-opus-5-6"
	ctx, headers := routeDecisionRosterCtx(base + ",header:" + headerSonnet + ",header:" + headerOpus)
	for _, tc := range []struct {
		header    string
		installed []string
		want      []string
	}{
		{"", nil, []string{base}},
		{base, nil, []string{base}},
		{"opus," + base, nil, []string{base}},
		{"sonnet," + base, nil, []string{base}},
		{"opus," + base + "," + headerOpus, nil, []string{base, headerOpus}},
		{"sonnet," + headerSonnet + "," + base, nil, []string{base, headerSonnet}},
		{headerSonnet, nil, []string{headerSonnet}},
		{headerOpus, nil, []string{headerOpus}},
		{headerSonnet + "," + headerOpus, nil, []string{headerSonnet, headerOpus}},
		{base + "," + headerSonnet + "," + headerOpus, []string{base, headerOpus}, []string{base, headerOpus}},
	} {
		t.Run(tc.header, func(t *testing.T) {
			store := newHistoryRowPinStore()
			selected := tc.want[0]
			fr := &fakeRouter{decision: hmmRouteDecision(selected, 0.9)}
			svc := newHMMRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret)
			reqCtx := context.WithValue(ctx, requestcontext.InstallationAllowedModelsContextKey{}, tc.installed)
			if tc.header != "" {
				subset, err := proxy.ParseAllowedModelsHeader(tc.header, tc.installed, nil, nil)
				require.NoError(t, err)
				reqCtx = context.WithValue(reqCtx, requestcontext.RequestAllowedModelsContextKey{}, subset)
			}
			result, err := svc.RouteAnthropicRequest(reqCtx, []byte(routeForceFollowUp), headers)
			require.NoError(t, err)
			require.ElementsMatch(t, tc.want, result.DecisionModels)
			require.Len(t, fr.capturedReq.Candidates.AllowedModels, len(tc.want))
			for _, model := range tc.want {
				require.Contains(t, fr.capturedReq.Candidates.AllowedModels, model)
			}
			require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
			reported := tc.want[len(tc.want)-1]
			applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, result.UsageToken, router.RouteUsageReport{Model: reported, InputTokens: 123})
			require.NoError(t, err)
			require.True(t, applied)
			assert.Equal(t, reported, store.historyRow().LastServedModel)
			assert.Equal(t, 123, store.historyRow().LastInputTokens)
		})
	}
}

func TestCompactRouteUsageRequiresDecisionTimeOptInForMarkedFallback(t *testing.T) {
	const base, headerSonnet, headerOpus = "claude-haiku-5-5", "claude-sonnet-5-6", "claude-opus-5-6"
	ctx, headers := routeDecisionRosterCtx(base + ",header:" + headerSonnet + ",header:" + headerOpus)
	for _, tc := range []struct {
		header string
		want   string
	}{
		{"", base},
		{base + ",opus", base},
		{base + "," + headerSonnet, base},
		{base + "," + headerOpus, headerOpus},
	} {
		t.Run(tc.header, func(t *testing.T) {
			store := newHistoryRowPinStore()
			svc := newHMMRouteDecisionSvc(&fakeRouter{decision: hmmRouteDecision(base, 0.9)}, store).WithPiHandoffSecret(routeUsageTestSecret)
			routeCtx := ctx
			if tc.header != "" {
				subset, err := proxy.ParseAllowedModelsHeader(tc.header, nil, nil, nil)
				require.NoError(t, err)
				routeCtx = context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, subset)
			}
			result, err := svc.RouteAnthropicRequest(routeCtx, []byte(routeForceFollowUp), headers)
			require.NoError(t, err)
			require.Equal(t, base, result.Model)
			require.Eventually(t, func() bool { return store.historyRow().LastServedModel == base }, 2*time.Second, 10*time.Millisecond)
			applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, result.UsageToken, router.RouteUsageReport{Model: headerOpus, InputTokens: 42})
			require.NoError(t, err)
			require.True(t, applied)
			assert.Equal(t, tc.want, store.historyRow().LastServedModel)
			assert.Equal(t, 42, store.historyRow().LastInputTokens)
		})
	}
}

func TestRouteAnthropicRequest_CompactExplicitOpenModelListStaysAHardLimit(t *testing.T) {
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx(openModelFlash + "," + openModelKimi)

	decision, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, []string{openModelFlash, openModelKimi}, decision.DecisionModels)
	require.NotNil(t, fr.capturedReq)
	assert.Equal(t, map[string]struct{}{openModelFlash: {}, openModelKimi: {}}, fr.capturedReq.Candidates.AllowedModels)
}

func TestRouteAnthropicRequest_CompactDecisionOnlyKeepsOpenModelProvidersForNativeServerTools(t *testing.T) {
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, newFakePinStore())
	ctx, headers := routeDecisionRosterCtx(openModelFlash + ",claude-sonnet-5-5")

	_, err := svc.RouteAnthropicRequest(ctx, []byte(routeDecisionWebSearchBody), headers)

	require.NoError(t, err)
	require.NotNil(t, fr.capturedReq)
	assert.Contains(t, fr.capturedReq.EnabledProviders, providers.ProviderDeepInfra)
	assert.Contains(t, fr.capturedReq.EnabledProviders, providers.ProviderFireworks)
	assert.Contains(t, fr.capturedReq.EnabledProviders, providers.ProviderAnthropic)
}

func TestRecordRouteUsage_OpenModelCallbackFeedsTheCacheAwareCostGate(t *testing.T) {
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx("")

	first, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Equal(t, openModelFlash, first.Model)
	require.NotEmpty(t, first.UsageToken)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	report := router.RouteUsageReport{Model: openModelFlash, InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, first.UsageToken, report)
	require.NoError(t, err)
	require.True(t, applied)
	row := store.historyRow()
	assert.Equal(t, openModelFlash, row.LastServedModel)
	assert.Equal(t, []int{9420, 9000, 300, 450}, []int{row.LastInputTokens, row.LastCachedReadTokens, row.LastCachedWriteTokens, row.LastOutputTokens})

	fr.decision = openModelRouteDecision(openModelKimi, 0.2)
	second, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)

	require.NoError(t, err)
	assert.Equal(t, openModelFlash, second.Model, "the warm open-model session must stay on its cached model")
}

func TestRecordRouteUsage_CrossProviderFallbackRecordsTheServingProvider(t *testing.T) {
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx("")

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	report := router.RouteUsageReport{Model: "claude-sonnet-5-5", InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)

	require.NoError(t, err)
	require.True(t, applied)
	row := store.historyRow()
	assert.Equal(t, "claude-sonnet-5-5", row.LastServedModel)
	assert.Equal(t, 120, row.LastInputTokens, "an Anthropic-served fallback keeps Anthropic's cache-exclusive input count")
	assert.Equal(t, providers.ProviderAnthropic, lastRecordedUsage(store).ServedProvider)
}

func TestRecordRouteUsage_ReportOutsideTheDecisionModelsKeepsTheRoutedBinding(t *testing.T) {
	store := newHistoryRowPinStore()
	fr := &fakeRouter{decision: openModelRouteDecision(openModelFlash, 0.9)}
	svc := newOpenModelRouteDecisionSvc(fr, store).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx(openModelFlash + "," + openModelKimi)

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	report := router.RouteUsageReport{Model: "claude-sonnet-5-5", InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)

	require.NoError(t, err)
	require.True(t, applied)
	row := store.historyRow()
	assert.Equal(t, openModelFlash, row.LastServedModel)
	assert.Equal(t, 9420, row.LastInputTokens)
	assert.Equal(t, providers.ProviderDeepInfra, lastRecordedUsage(store).ServedProvider)
}

func TestRecordRouteUsage_GatewayFallbackBetweenClaudeModelsKeepsTheGatewayProvider(t *testing.T) {
	store := newHistoryRowPinStore()
	decision := hmmRouteDecision("claude-opus-5-5", 0.9)
	decision.Provider = providers.ProviderAnthropicGateway
	fr := &fakeRouter{decision: decision}
	clients := map[string]providers.Client{
		providers.ProviderAnthropic:        &fakeProvider{},
		providers.ProviderAnthropicGateway: &fakeProvider{},
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(clients), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx(claudeRouteDecisionModels)
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("gateway-key"), BaseURL: "https://gateway.example.com"},
	})

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	report := router.RouteUsageReport{Model: "claude-sonnet-5-5", InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450}
	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)

	require.NoError(t, err)
	require.True(t, applied)
	assert.Equal(t, "claude-sonnet-5-5", store.historyRow().LastServedModel)
	assert.Equal(t, 120, store.historyRow().LastInputTokens)
	assert.Equal(t, providers.ProviderAnthropicGateway, lastRecordedUsage(store).ServedProvider, "a fallback the routed gateway also serves stays on that gateway")
}

func recordTwoGatewayFallbackUsage(t *testing.T, report router.RouteUsageReport, anthropicGatewayAliases map[string]string) *historyRowPinStore {
	t.Helper()
	store := newHistoryRowPinStore()
	decision := hmmRouteDecision("gpt-6-luna", 0.9)
	decision.Provider = providers.ProviderOpenAIGateway
	fr := &fakeRouter{decision: decision}
	clients := map[string]providers.Client{
		providers.ProviderAnthropic:        &fakeProvider{},
		providers.ProviderAnthropicGateway: &fakeProvider{},
		providers.ProviderOpenAIGateway:    &fakeProvider{},
	}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(clients), nil, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).WithPiHandoffSecret(routeUsageTestSecret)
	ctx, headers := routeDecisionRosterCtx("gpt-6-luna,claude-opus-5-5")
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
		{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("gateway-key"), BaseURL: "https://gateway.example.com", ModelAliases: anthropicGatewayAliases},
		{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("gateway-key"), BaseURL: "https://gateway.example.com/v1"},
	})

	routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

	applied, err := proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)
	require.NoError(t, err)
	require.True(t, applied)
	return store
}

func claudeFallbackReport(servedBy string) router.RouteUsageReport {
	return router.RouteUsageReport{Model: "claude-opus-5-5", InputTokens: 120, CacheReadInputTokens: 9000, CacheCreationInputTokens: 300, OutputTokens: 450, ServedBy: servedBy}
}

func TestRecordRouteUsage_OpenAIGatewayFallbackToClaudeStaysOnTheRoutedGateway(t *testing.T) {
	store := recordTwoGatewayFallbackUsage(t, claudeFallbackReport(""), nil)

	assert.Equal(t, "claude-opus-5-5", store.historyRow().LastServedModel)
	assert.Equal(t, 9420, store.historyRow().LastInputTokens)
	assert.Equal(t, providers.ProviderOpenAIGateway, lastRecordedUsage(store).ServedProvider, "the routed gateway serves the fallback it reports")
}

func TestRecordRouteUsage_ServedByRecordsTheReportedGateway(t *testing.T) {
	store := recordTwoGatewayFallbackUsage(t, claudeFallbackReport(providers.ProviderAnthropicGateway), nil)

	assert.Equal(t, "claude-opus-5-5", store.historyRow().LastServedModel)
	assert.Equal(t, 120, store.historyRow().LastInputTokens, "the Anthropic gateway reports cache-exclusive input tokens")
	assert.Equal(t, providers.ProviderAnthropicGateway, lastRecordedUsage(store).ServedProvider)
}

func TestRecordRouteUsage_ServedByIsIgnoredWhenTheReportedModelIsNot(t *testing.T) {
	report := claudeFallbackReport(providers.ProviderAnthropicGateway)
	report.Model = "claude-opus-5-5-provider-native"
	store := recordTwoGatewayFallbackUsage(t, report, map[string]string{"gpt-6-luna": "gpt-6-luna"})

	assert.Equal(t, "gpt-6-luna", store.historyRow().LastServedModel)
	assert.Equal(t, 9420, store.historyRow().LastInputTokens)
	assert.Equal(t, providers.ProviderOpenAIGateway, lastRecordedUsage(store).ServedProvider)
}

func TestRecordRouteUsage_ServedByOutsideTheRequestProvidersIsIgnored(t *testing.T) {
	for _, servedBy := range []string{providers.ProviderAnthropic, "not-a-provider"} {
		t.Run(servedBy, func(t *testing.T) {
			store := recordTwoGatewayFallbackUsage(t, claudeFallbackReport(servedBy), nil)

			assert.Equal(t, 9420, store.historyRow().LastInputTokens)
			assert.Equal(t, providers.ProviderOpenAIGateway, lastRecordedUsage(store).ServedProvider)
		})
	}
}

func lastRecordedUsage(store *historyRowPinStore) sessionpin.Usage {
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.usages) == 0 {
		return sessionpin.Usage{}
	}
	return store.usages[len(store.usages)-1]
}
