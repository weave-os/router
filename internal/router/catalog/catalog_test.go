package catalog

import (
	"slices"
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCatalog_NoDuplicateIDs(t *testing.T) {
	seen := make(map[string]struct{}, len(Models))
	for _, m := range Models {
		_, dup := seen[m.ID]
		require.False(t, dup, "duplicate model ID %q in catalog", m.ID)
		seen[m.ID] = struct{}{}
	}
}

func TestCatalog_EveryModelHasAtLeastOneBinding(t *testing.T) {
	for _, m := range Models {
		require.NotEmpty(t, m.Providers, "model %q has empty Providers list", m.ID)
	}
}

func TestCatalog_BindingsReferenceCanonicalProviders(t *testing.T) {
	known := map[string]struct{}{
		providers.ProviderAnthropic:            {},
		providers.ProviderOpenAI:               {},
		providers.ProviderGoogle:               {},
		providers.ProviderOpenRouter:           {},
		providers.ProviderFireworks:            {},
		providers.ProviderDeepInfra:            {},
		providers.ProviderBedrock:              {},
		providers.ProviderMakora:               {},
		providers.ProviderMiniMax:              {},
		providers.ProviderTogether:             {},
		providers.ProviderXAI:                  {},
		providers.ProviderMeta:                 {},
		providers.ProviderWafer:                {},
		providers.ProviderWaferAnthropic:       {},
		providers.ProviderConcentrate:          {},
		providers.ProviderConcentrateAnthropic: {},
		providers.ProviderAnthropicGateway:     {},
		providers.ProviderOpenAIGateway:        {},
	}
	for _, m := range Models {
		for i, b := range m.Providers {
			_, ok := known[b.Provider]
			require.Truef(t, ok, "model %q binding %d uses unknown provider %q", m.ID, i, b.Provider)
		}
	}
}

func TestCatalog_OnlyFirstPartyAnthropicAcceptsCrossModelThinkingSignatures(t *testing.T) {
	for _, m := range Models {
		for _, b := range m.Providers {
			assert.Equal(t, b.Provider == providers.ProviderAnthropic, b.AcceptsCrossModelThinkingSignatures,
				"%s via %s: thinking signatures are platform-bound; only first-party Anthropic validates another Claude model's", m.ID, b.Provider)
		}
	}
}

func TestCatalog_CodexSubscriptionModelsUseOpenAI(t *testing.T) {
	for _, model := range Models {
		if !model.CodexSubscription {
			continue
		}
		require.NotEmpty(t, model.Providers, "Codex subscription model %q has no provider", model.ID)
		assert.Equal(t, providers.ProviderOpenAI, model.Providers[0].Provider,
			"Codex subscription model %q must resolve through native OpenAI", model.ID)
	}
}

func TestCatalog_BindingsHavePositivePrice(t *testing.T) {
	for _, m := range Models {
		for i, b := range m.Providers {
			assert.Greaterf(t, b.Price.InputUSDPer1M, 0.0, "%s binding %d (%s) has non-positive InputUSDPer1M", m.ID, i, b.Provider)
			assert.Greaterf(t, b.Price.OutputUSDPer1M, 0.0, "%s binding %d (%s) has non-positive OutputUSDPer1M", m.ID, i, b.Provider)
			previousThreshold := 0
			for step := b.Price.LongContext; step != nil; step = step.Above {
				assert.Greaterf(t, step.ThresholdTokens, previousThreshold, "%s binding %d (%s) long-context thresholds must be positive and ascending", m.ID, i, b.Provider)
				assert.Greaterf(t, step.InputUSDPer1M, 0.0, "%s binding %d (%s) has non-positive long-context input price", m.ID, i, b.Provider)
				assert.Greaterf(t, step.OutputUSDPer1M, 0.0, "%s binding %d (%s) has non-positive long-context output price", m.ID, i, b.Provider)
				assert.Lessf(t, step.ThresholdTokens, ContextWindowFor(m.ID), "%s binding %d (%s) long-context threshold must be below its context window", m.ID, i, b.Provider)
				previousThreshold = step.ThresholdTokens
			}
		}
	}
}

func TestByID_DateStrippedFallback(t *testing.T) {
	m, ok := ByID("claude-opus-4-7-20251001")
	require.True(t, ok)
	assert.Equal(t, "claude-opus-4-7", m.ID)
}

func TestByID_OpenAIDashedDateStrippedFallback(t *testing.T) {
	m, ok := ByID("gpt-4o-2024-08-06")
	require.True(t, ok)
	assert.Equal(t, "gpt-4o", m.ID)

	p, ok := PriceFor(providers.ProviderOpenAI, "gpt-4o-2024-08-06")
	require.True(t, ok)
	assert.Greater(t, p.InputUSDPer1M, 0.0)
}

func TestByID_UnknownReturnsFalse(t *testing.T) {
	_, ok := ByID("definitely-not-a-model")
	assert.False(t, ok)
}

func TestCodexSubscriptionCoverageComesFromCatalog(t *testing.T) {
	assert.ElementsMatch(t, []string{
		"gpt-5.6-luna",
		"gpt-5.6-sol",
		"gpt-5.6-terra",
		"gpt-6-luna",
		"gpt-6-sol",
		"gpt-6.1-sol",
		"gpt-6.1-terra",
		"gpt-6.2-sol",
	}, CodexSubscriptionModels())
	assert.True(t, CodexSubscriptionCoversModel("gpt-6-luna"))
	assert.False(t, CodexSubscriptionCoversModel("gpt-5.4-nano"))
	assert.False(t, CodexSubscriptionCoversModel("gpt-5.6-luna-pro"))
	assert.False(t, CodexSubscriptionCoversModel("gpt-6-luna-2026-10-01"))
}

func TestPriceFor_UnknownProviderForKnownModel(t *testing.T) {
	_, ok := PriceFor(providers.ProviderOpenAI, "claude-opus-4-7")
	assert.False(t, ok)
}

func TestPriceFor_KnownPair(t *testing.T) {
	p, ok := PriceFor(providers.ProviderAnthropic, "claude-opus-4-7")
	require.True(t, ok)
	assert.InDelta(t, 5.00, p.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 0.10, p.CacheReadMultiplier, 1e-9)
}

func TestPrimaryPriceFor_LegacyOpusIDsResolve(t *testing.T) {
	cases := []struct {
		id             string
		inputUSDPer1M  float64
		outputUSDPer1M float64
	}{
		{"claude-opus-4-0", 15.00, 75.00},
		{"claude-opus-4-1", 15.00, 75.00},
		{"claude-opus-4-5", 5.00, 25.00},
	}
	for _, tc := range cases {
		p, ok := PrimaryPriceFor(tc.id)
		require.True(t, ok, "%s must resolve to a catalog entry", tc.id)
		assert.InDelta(t, tc.inputUSDPer1M, p.InputUSDPer1M, 1e-9, "%s input price", tc.id)
		assert.InDelta(t, tc.outputUSDPer1M, p.OutputUSDPer1M, 1e-9, "%s output price", tc.id)
	}
}

func TestSpendReportingModels_ArePricedButNeverRoutable(t *testing.T) {
	prices := map[string]Pricing{}
	for _, m := range SpendReportingModels {
		require.NotEmpty(t, m.Providers, "%s needs a priced binding", m.ID)
		prices[m.ID] = m.Providers[0].Price
		reported, priced := PricedModel(m.ID)
		assert.True(t, priced, "%s must resolve a reporting price", m.ID)
		assert.Equal(t, m.Providers[0].Price, reported.Providers[0].Price, "%s reporting price", m.ID)
		_, billable := PrimaryPriceFor(m.ID)
		assert.False(t, billable, "%s is for reporting, never billing", m.ID)
		_, servable := ByID(m.ID)
		assert.False(t, servable, "%s must stay out of the served catalog", m.ID)
		assert.Equal(t, TierUnknown, TierFor(m.ID), "%s must stay out of routing tiers", m.ID)
	}
	assert.Equal(t, map[string]Pricing{
		"claude-fable-5-1":           {InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheReadMultiplier: 0.025, USInferenceGeoMultiplier: USInferenceGeoMultiplier},
		"inclusionai/ling-3.0-flash": {InputUSDPer1M: 0.060, OutputUSDPer1M: 0.180, CacheReadMultiplier: 0.20},
		"claude-sonnet-4":            {InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10},
		"x-ai/grok-4.5-fast":         {InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.15, LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.15}},
		"x-ai/grok-4.6-fast":         {InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25, LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.25}},
		"x-ai/grok-4.7-fast":         {InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25, LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.25}},
		"gpt-5.6":                    {InputUSDPer1M: 5.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 0.10},
		"gpt-image-2":                {InputUSDPer1M: 5.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.25},
		"o1":                         {InputUSDPer1M: 15.00, OutputUSDPer1M: 60.00, CacheReadMultiplier: 0.50},
		"o1-mini":                    {InputUSDPer1M: 1.10, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.50},
		"o3":                         {InputUSDPer1M: 2.00, OutputUSDPer1M: 8.00, CacheReadMultiplier: 0.25},
		"o3-mini":                    {InputUSDPer1M: 1.10, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.50},
		"o4-mini":                    {InputUSDPer1M: 1.10, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.25},
		"o3-pro":                     {InputUSDPer1M: 20.00, OutputUSDPer1M: 80.00, CacheReadMultiplier: 1.00},
		"o1-pro":                     {InputUSDPer1M: 150.00, OutputUSDPer1M: 600.00, CacheReadMultiplier: 1.00},
		"gpt-4o-mini-transcribe":     {InputUSDPer1M: 1.25, OutputUSDPer1M: 5.00, CacheReadMultiplier: 1.00},
		"gpt-4o-mini-tts":            {InputUSDPer1M: 0.60, OutputUSDPer1M: 12.00, CacheReadMultiplier: 1.00},
		"gpt-4-turbo":                {InputUSDPer1M: 10.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 1.00},
		"gpt-4":                      {InputUSDPer1M: 30.00, OutputUSDPer1M: 60.00, CacheReadMultiplier: 1.00},
		"gpt-3.5-turbo":              {InputUSDPer1M: 0.50, OutputUSDPer1M: 1.50, CacheReadMultiplier: 1.00},
		"text-embedding-3-small":     {InputUSDPer1M: 0.02, CacheReadMultiplier: 1.00},
		"text-embedding-3-large":     {InputUSDPer1M: 0.13, CacheReadMultiplier: 1.00},
		"text-embedding-ada-002":     {InputUSDPer1M: 0.10, CacheReadMultiplier: 1.00},
	}, prices)
}

func TestPricedModel_PricesEveryOpenAIAPIModelAtItsListRate(t *testing.T) {
	listRates := map[string]struct{ input, cachedInput, output float64 }{
		"gpt-5.5-pro":            {30.00, 30.00, 180.00},
		"gpt-5.5":                {5.00, 0.50, 30.00},
		"gpt-5.4-pro":            {30.00, 30.00, 180.00},
		"gpt-5.4-nano":           {0.20, 0.02, 1.25},
		"gpt-5.4-mini":           {0.75, 0.075, 4.50},
		"gpt-5.4":                {2.50, 0.25, 15.00},
		"gpt-4o-mini":            {0.15, 0.075, 0.60},
		"gpt-4o":                 {2.50, 1.25, 10.00},
		"gpt-4.1-nano":           {0.10, 0.025, 0.40},
		"gpt-4.1-mini":           {0.40, 0.10, 1.60},
		"gpt-4.1":                {2.00, 0.50, 8.00},
		"gpt-4-turbo":            {10.00, 10.00, 30.00},
		"gpt-4":                  {30.00, 30.00, 60.00},
		"gpt-3.5-turbo":          {0.50, 0.50, 1.50},
		"o4-mini":                {1.10, 0.275, 4.40},
		"o3-pro-2025-06-10":      {20.00, 20.00, 80.00},
		"o1-pro-2025-03-19":      {150.00, 150.00, 600.00},
		"gpt-4o-mini-transcribe": {1.25, 1.25, 5.00},
		"gpt-4o-mini-tts":        {0.60, 0.60, 12.00},
		"o3-mini":                {1.10, 0.55, 4.40},
		"o3":                     {2.00, 0.50, 8.00},
		"o1-mini":                {1.10, 0.55, 4.40},
		"o1":                     {15.00, 7.50, 60.00},
		"text-embedding-3-small": {0.02, 0.02, 0.00},
		"text-embedding-3-large": {0.13, 0.13, 0.00},
		"text-embedding-ada-002": {0.10, 0.10, 0.00},
	}
	for id, want := range listRates {
		m, ok := PricedModel(id)
		require.True(t, ok, "%s must have a reporting price", id)
		var price Pricing
		for _, b := range m.Providers {
			if b.Provider == providers.ProviderOpenAI {
				price = b.Price
			}
		}
		assert.InDelta(t, want.input, price.InputUSDPer1M, 1e-9, "%s input", id)
		assert.InDelta(t, want.cachedInput, price.InputUSDPer1M*price.CacheReadMultiplier, 1e-9, "%s cached input", id)
		assert.InDelta(t, want.output, price.OutputUSDPer1M, 1e-9, "%s output", id)
	}
}

func TestSpendReportingAliases_NameOnlyUnservedSpellingsOfPricedModels(t *testing.T) {
	spendReporting := map[string]bool{}
	for _, m := range SpendReportingModels {
		spendReporting[m.ID] = true
	}
	for alias, target := range SpendReportingAliases {
		_, aliasServed := ByID(alias)
		assert.False(t, aliasServed || spendReporting[alias], "%s is a catalog model, not an alias", alias)
		_, targetServed := ByID(target)
		assert.True(t, targetServed || spendReporting[target], "%s aliases %s, which the catalog does not price", alias, target)
	}
}

func TestPricedModel_ResolvesSpendReportingAliasesAndModels(t *testing.T) {
	for alias, target := range SpendReportingAliases {
		m, ok := PricedModel(alias)
		require.True(t, ok, "%s must price", alias)
		assert.Equal(t, target, m.ID, "%s must price as %s", alias, target)
		dated, ok := PricedModel(alias + "-20260101")
		require.True(t, ok, "%s with a date suffix must price", alias)
		assert.Equal(t, target, dated.ID, "%s with a date suffix must price as %s", alias, target)
	}
	datedImage, ok := PricedModel("gpt-image-2-20260101")
	require.True(t, ok)
	assert.Equal(t, "gpt-image-2", datedImage.ID)
	image, ok := PricedModel("gpt-image-2")
	require.True(t, ok, "Codex image passthrough model gpt-image-2 must have a reporting price")
	assert.Equal(t, Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.25}, image.Providers[0].Price)
	_, ok = PricedModel("not-a-catalog-model")
	assert.False(t, ok)
}

func TestSpendReportingModelsAndAliases_NeverEnterRoutingTargets(t *testing.T) {
	everyProvider := map[string]struct{}{}
	for _, m := range PricedModels() {
		for _, b := range m.Providers {
			everyProvider[b.Provider] = struct{}{}
		}
	}
	spendReportingIDs := make([]string, 0, len(SpendReportingModels)+len(SpendReportingAliases))
	for _, m := range SpendReportingModels {
		spendReportingIDs = append(spendReportingIDs, m.ID)
	}
	for alias := range SpendReportingAliases {
		spendReportingIDs = append(spendReportingIDs, alias)
	}
	routingTargets := RoutingTargetSet(everyProvider)
	hmmTargets := HMMRoutingTargetSet(everyProvider)
	for _, id := range spendReportingIDs {
		assert.NotContains(t, routingTargets, id, "%s must never be a routing target", id)
		assert.NotContains(t, hmmTargets, id, "%s must never be an HMM routing target", id)
		_, resolvable := ResolveBinding(id, everyProvider)
		assert.False(t, resolvable, "%s must never resolve to a serving binding", id)
	}
}

func TestResolveBinding_PicksFirstAvailable(t *testing.T) {
	avail := map[string]struct{}{providers.ProviderAnthropic: {}}
	b, ok := ResolveBinding("claude-opus-4-7", avail)
	require.True(t, ok)
	assert.Equal(t, providers.ProviderAnthropic, b.Provider)

	availNoAnthropic := map[string]struct{}{providers.ProviderOpenAI: {}}
	_, ok = ResolveBinding("claude-opus-4-7", availNoAnthropic)
	assert.False(t, ok)
}

func TestTierFor_KnownAndUnknown(t *testing.T) {
	assert.Equal(t, TierHigh, TierFor("claude-opus-4-7"))
	assert.Equal(t, TierLow, TierFor("claude-haiku-4-5"))
	assert.Equal(t, TierLow, TierFor("google/gemma-4-26b-a4b-it"))
	assert.Equal(t, TierUnknown, TierFor("definitely-not-a-model"))
}

func TestResolveBinding_GemmaUsesNativeGoogleUpstreamID(t *testing.T) {
	b, ok := ResolveBinding("google/gemma-4-26b-a4b-it", map[string]struct{}{providers.ProviderGoogle: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderGoogle, b.Provider)
	assert.Equal(t, "gemma-4-26b-a4b-it", b.UpstreamID)
}

func TestResolveBinding_MiniMaxUsesNativeModelIDs(t *testing.T) {
	cases := []struct {
		model                                       string
		input, output                               float64
		longContextInput, longContextOutput         float64
		fastInput, fastOutput                       float64
		fastLongContextInput, fastLongContextOutput float64
	}{
		{"gpt-6.2-sol", 2, 10, 4, 15, 4, 20, 8, 30},
		{"gpt-6.2-astra", 8, 40, 16, 60, 16, 80, 32, 120},
		{"gpt-6.3-astra", 8, 40, 16, 60, 16, 80, 32, 120},
	}
	for _, tc := range cases {
		m, ok := ByID(tc.model)
		require.True(t, ok, tc.model)
		binding := m.Providers[0]
		for _, tier := range []struct {
			price                                       Pricing
			wantInput, wantOutput                       float64
			wantLongContextInput, wantLongContextOutput float64
		}{
			{binding.Price, tc.input, tc.output, tc.longContextInput, tc.longContextOutput},
			{binding.FastPrice, tc.fastInput, tc.fastOutput, tc.fastLongContextInput, tc.fastLongContextOutput},
		} {
			assert.InDelta(t, tier.wantInput, tier.price.InputUSDPer1M, 1e-9, tc.model)
			assert.InDelta(t, tier.wantOutput, tier.price.OutputUSDPer1M, 1e-9, tc.model)
			assert.InDelta(t, 0.05, tier.price.CacheReadMultiplier, 1e-9, tc.model)
			require.NotNil(t, tier.price.LongContext, tc.model)
			assert.InDelta(t, tier.wantLongContextInput, tier.price.LongContext.InputUSDPer1M, 1e-9, tc.model)
			assert.InDelta(t, tier.wantLongContextOutput, tier.price.LongContext.OutputUSDPer1M, 1e-9, tc.model)
			assert.InDelta(t, 0.05, tier.price.LongContext.CacheReadMultiplier, 1e-9, tc.model)
		}
	}

	assert.True(t, SupportsFastMode("gpt-6.2-sol"))
	assert.True(t, SupportsFastMode("gpt-6.2-astra"))
	assert.True(t, SupportsFastMode("gpt-6.3-astra"))
	assert.True(t, CodexSubscriptionCoversModel("gpt-6.2-sol"))
	assert.False(t, CodexSubscriptionCoversModel("gpt-6.2-astra"))
	assert.False(t, CodexSubscriptionCoversModel("gpt-6.3-astra"))
}

func TestValidateDeployed_FlagsMissingAndUntiered(t *testing.T) {
	err := ValidateDeployed([]string{"claude-opus-4-7"})
	require.NoError(t, err)

	err = ValidateDeployed([]string{"definitely-not-a-model"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "definitely-not-a-model")

	err = ValidateDeployed([]string{"gpt-4o"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gpt-4o")
}

func TestResolveBinding_WaferTrailingBindings(t *testing.T) {
	b, ok := ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{providers.ProviderDeepInfra: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderDeepInfra, b.Provider)
	assert.Equal(t, "zai-org/GLM-5.3-Flash", b.UpstreamID)

	b, ok = ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{
		providers.ProviderMakora: {}, providers.ProviderTogether: {}, providers.ProviderFireworks: {},
	})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderMakora, b.Provider)
	assert.Equal(t, "zai-org/GLM-5.3-Flash", b.UpstreamID)

	b, ok = ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{providers.ProviderFireworks: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderFireworks, b.Provider)
	assert.Equal(t, "accounts/fireworks/models/glm-5p3-flash", b.UpstreamID)

	b, ok = ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{providers.ProviderWafer: {}, providers.ProviderFireworks: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderWafer, b.Provider)

	b, ok = ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{providers.ProviderTogether: {}, providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderTogether, b.Provider)
	assert.Equal(t, "zai-org/GLM-5.3-Flash", b.UpstreamID)

	b, ok = ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderWafer, b.Provider)
	assert.Equal(t, "GLM-5.3-Flash", b.UpstreamID)

	b, ok = ResolveBinding("z-ai/glm-5.3-flash", map[string]struct{}{providers.ProviderWaferAnthropic: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderWaferAnthropic, b.Provider)

	b, ok = ResolveBinding("z-ai/glm-5.3", map[string]struct{}{providers.ProviderFireworks: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderFireworks, b.Provider)
	assert.Equal(t, "accounts/fireworks/models/glm-5p3", b.UpstreamID)

	b, ok = ResolveBinding("z-ai/glm-5.2", map[string]struct{}{providers.ProviderTogether: {}, providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderTogether, b.Provider)

	_, ok = ResolveBinding("z-ai/glm-5.2", map[string]struct{}{providers.ProviderWafer: {}})
	assert.False(t, ok)

	_, ok = ResolveBinding("z-ai/glm-5.2", map[string]struct{}{providers.ProviderWaferAnthropic: {}})
	assert.False(t, ok)

	_, ok = ResolveBinding("z-ai/glm-5.2", map[string]struct{}{providers.ProviderWafer: {}, providers.ProviderWaferAnthropic: {}})
	assert.False(t, ok)

	b, ok = ResolveBinding("moonshotai/kimi-k3.1", map[string]struct{}{providers.ProviderFireworks: {}, providers.ProviderTogether: {}, providers.ProviderOpenRouter: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderFireworks, b.Provider)
	assert.Equal(t, "accounts/fireworks/models/kimi-k3p1-pro", b.UpstreamID)

	b, ok = ResolveBinding("moonshotai/kimi-k3.1", map[string]struct{}{providers.ProviderTogether: {}, providers.ProviderOpenRouter: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderTogether, b.Provider)
	assert.Equal(t, "moonshotai/Kimi-K3.1-Pro", b.UpstreamID)

	b, ok = ResolveBinding("moonshotai/kimi-k3.1", map[string]struct{}{providers.ProviderOpenRouter: {}})
	require.True(t, ok)
	assert.Equal(t, "moonshotai/kimi-k3.1-pro", UpstreamIDFor("moonshotai/kimi-k3.1", b.UpstreamID))

	b, ok = ResolveBinding("moonshotai/kimi-k3", map[string]struct{}{providers.ProviderOpenRouter: {}, providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenRouter, b.Provider)

	b, ok = ResolveBinding("moonshotai/kimi-k3", map[string]struct{}{providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, "Kimi-K3", b.UpstreamID)

	b, ok = ResolveBinding("moonshotai/kimi-k3", map[string]struct{}{providers.ProviderWaferAnthropic: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderWaferAnthropic, b.Provider)
	assert.Equal(t, "Kimi-K3", b.UpstreamID)

	b, ok = ResolveBinding("deepseek/deepseek-v4-flash", map[string]struct{}{providers.ProviderOpenRouter: {}, providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderOpenRouter, b.Provider)

	b, ok = ResolveBinding("deepseek/deepseek-v4-flash", map[string]struct{}{providers.ProviderWafer: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderWafer, b.Provider)
	assert.Equal(t, "DeepSeek-V4-Flash-0731-Fast", b.UpstreamID)

	b, ok = ResolveBinding("deepseek/deepseek-v4-flash", map[string]struct{}{providers.ProviderWaferAnthropic: {}})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderWaferAnthropic, b.Provider)
	assert.Equal(t, "DeepSeek-V4-Flash-0731-Fast", b.UpstreamID)
}

func TestGLM53FlashProviderPricing(t *testing.T) {
	for _, provider := range []string{providers.ProviderDeepInfra, providers.ProviderMakora, providers.ProviderFireworks} {
		t.Run(provider, func(t *testing.T) {
			p, ok := PriceFor(provider, "z-ai/glm-5.3-flash")
			require.True(t, ok)
			assert.InDelta(t, 0.150, p.InputUSDPer1M, 1e-9)
			assert.InDelta(t, 0.500, p.OutputUSDPer1M, 1e-9)
			assert.InDelta(t, 0.03/0.150, p.CacheReadMultiplier, 1e-9)
		})
	}
}

func TestMaxCandidateProviders(t *testing.T) {
	for _, model := range []string{
		"inclusionai/ling-3.2-flash",
		"tencent/hy4-flash",
		"xiaomi/mimo-v2.6-flash",
		"xiaomi/mimo-v2.6-pro",
	} {
		binding, ok := ResolveBinding(model, map[string]struct{}{providers.ProviderDeepInfra: {}})
		require.True(t, ok, "DeepInfra should resolve %s", model)
		assert.Equal(t, providers.ProviderDeepInfra, binding.Provider)
	}

	hy4Binding, ok := ResolveBinding("tencent/hy4-flash", map[string]struct{}{
		providers.ProviderDeepInfra: {}, providers.ProviderFireworks: {},
	})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderFireworks, hy4Binding.Provider,
		"Hy4 Flash is Fireworks-primary")
	assert.Equal(t, "accounts/fireworks/models/hy4-flash", hy4Binding.UpstreamID)

	deepSeekBinding, ok := ResolveBinding("deepseek/deepseek-v4.1-flash", map[string]struct{}{
		providers.ProviderDeepInfra: {}, providers.ProviderFireworks: {},
	})
	require.True(t, ok)
	assert.Equal(t, providers.ProviderFireworks, deepSeekBinding.Provider,
		"DeepSeek V4.1 Flash remains Fireworks-primary")
}

func TestProviderBindingAcceptsImageCount(t *testing.T) {
	for _, tc := range []struct {
		name string
		cap  int
		n    int
		want bool
	}{
		{name: "unknown cap", cap: 0, n: 17, want: true},
		{name: "below cap", cap: 4, n: 3, want: true},
		{name: "at cap", cap: 4, n: 4, want: true},
		{name: "above cap", cap: 4, n: 5, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, (ProviderBinding{MaxImagesPerRequest: tc.cap}).AcceptsImageCount(tc.n))
		})
	}
}

func TestAcceptsImageCount(t *testing.T) {
	mimo := "xiaomi/mimo-v2.6-pro"
	tests := []struct {
		name      string
		model     string
		count     int
		providers map[string]struct{}
		want      bool
	}{
		{name: "zero images", model: mimo, count: 0, providers: map[string]struct{}{providers.ProviderDeepInfra: {}}, want: true},
		{name: "within deepinfra cap", model: mimo, count: 4, providers: map[string]struct{}{providers.ProviderDeepInfra: {}}, want: true},
		{name: "over cap with all bindings", model: mimo, count: 17, want: true},
		{name: "over cap with both bindings", model: mimo, count: 17, providers: map[string]struct{}{providers.ProviderDeepInfra: {}, providers.ProviderOpenRouter: {}}, want: true},
		{name: "over cap with deepinfra only", model: mimo, count: 17, providers: map[string]struct{}{providers.ProviderDeepInfra: {}}, want: false},
		{name: "no enabled catalog binding", model: mimo, count: 17, providers: map[string]struct{}{providers.ProviderAnthropic: {}}, want: true},
		{name: "text-only model", model: "qwen/qwen3-235b-a22b-2507", count: 1, want: false},
		{name: "unknown model", model: "unknown/model", count: 17, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, AcceptsImageCount(tc.model, tc.count, tc.providers))
		})
	}
}

func TestMiMoV26ProDeepInfraImageLimit(t *testing.T) {
	binding, ok := BindingFor("xiaomi/mimo-v2.6-pro", providers.ProviderDeepInfra)
	require.True(t, ok)
	assert.Equal(t, 4, binding.MaxImagesPerRequest)
}

func TestWaferPricing(t *testing.T) {
	cases := []struct {
		model     string
		inputUSD  float64
		outputUSD float64
		cacheRead float64
	}{
		{"z-ai/glm-5.3-flash", 0.150, 0.500, 0.03 / 0.150},
		{"moonshotai/kimi-k3", 3.000, 15.000, 0.10},
		{"deepseek/deepseek-v4-flash", 0.280, 0.560, 0.07 / 0.280},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			for _, provider := range []string{providers.ProviderWafer, providers.ProviderWaferAnthropic} {
				p, ok := PriceFor(provider, tc.model)
				require.True(t, ok)
				assert.InDelta(t, tc.inputUSD, p.InputUSDPer1M, 1e-9)
				assert.InDelta(t, tc.outputUSD, p.OutputUSDPer1M, 1e-9)
				assert.InDelta(t, tc.cacheRead, p.CacheReadMultiplier, 1e-9)
			}
		})
	}
}

func TestAnthropicGatewayPricesCacheReadsLikeDirectAnthropic(t *testing.T) {
	for _, model := range []string{"claude-opus-5", "claude-sonnet-5", "claude-opus-4-8"} {
		t.Run(model, func(t *testing.T) {
			gateway, ok := PriceFor(providers.ProviderAnthropicGateway, model)
			require.True(t, ok)
			direct, ok := PriceFor(providers.ProviderAnthropic, model)
			require.True(t, ok)

			assert.InDelta(t, 0.10, gateway.CacheReadMultiplier, 1e-9)
			assert.InDelta(t,
				EffectiveInputCost(0, 0, 1_000_000, direct, providers.ProviderAnthropic, UsageModifiers{}),
				EffectiveInputCost(0, 0, 1_000_000, gateway, providers.ProviderAnthropicGateway, UsageModifiers{}),
				1e-9,
			)
		})
	}
}

func TestSonnet55AnthropicCacheReadMultiplier(t *testing.T) {
	for _, provider := range []string{providers.ProviderAnthropic, providers.ProviderAnthropicGateway} {
		t.Run(provider, func(t *testing.T) {
			price, ok := PriceFor(provider, "claude-sonnet-5-5")
			require.True(t, ok)
			assert.InDelta(t, 0.05, price.EffectiveCacheReadMultiplier(), 1e-9)
		})
	}
}

func TestSubscriptionOverflowBindingsStayOutOfRouting(t *testing.T) {
	openRouterOnly := map[string]struct{}{providers.ProviderOpenRouter: {}}
	_, routable := RoutingTargetSet(openRouterOnly)["claude-opus-4-7"]
	assert.False(t, routable, "an overflow binding must not make a model routable")
	_, ok := ResolveBinding("claude-opus-4-7", openRouterOnly)
	assert.False(t, ok)
	assert.Empty(t, EnumerateBindings("gpt-5.4", openRouterOnly))
	assert.Equal(t, providers.ProviderOpenRouter, CustomProviderFor("claude-opus-4-7", openRouterOnly, map[string][]string{"claude-opus-4-7": {providers.ProviderOpenRouter}}),
		"a BYOK alias must still bind where only an overflow binding exists")

	binding, ok := BindingFor("claude-opus-4-7", providers.ProviderOpenRouter)
	require.True(t, ok)
	assert.True(t, binding.SubscriptionOverflowOnly)
	assert.Equal(t, "anthropic/claude-opus-4.7", binding.UpstreamID)
	price, ok := PriceFor(providers.ProviderOpenRouter, "claude-opus-4-7")
	require.True(t, ok)
	assert.Equal(t, binding.Price, price)
}

func TestSubscriptionOverflowBindingsTrailOpenRouterVendorModels(t *testing.T) {
	for _, model := range Models {
		for index, binding := range model.Providers {
			if !binding.SubscriptionOverflowOnly {
				continue
			}
			assert.Equal(t, providers.ProviderOpenRouter, binding.Provider, model.ID)
			assert.Equal(t, len(model.Providers)-1, index, "%s: overflow binding must trail every routable binding", model.ID)
			assert.NotEmpty(t, binding.UpstreamID, model.ID)
		}
	}
}

func TestCustomToolUnsupportedSet(t *testing.T) {
	set := CustomToolUnsupportedSet()
	assert.Contains(t, set, ModelMiMoV26Pro)
	assert.NotContains(t, set, ModelMiMoV26Flash)
	assert.NotContains(t, set, ModelIDClaudeOpus47.String())
}

func TestTier_OrderingIsAscendingByCapability(t *testing.T) {
	assert.Less(t, TierUnknown, TierLow)
	assert.Less(t, TierLow, TierMid, "the planner upgrades a pin when freshTier > pinTier")
	assert.Less(t, TierMid, TierHigh)
}

func TestPricing_ZeroCacheMultipliersFallBackToDefaults(t *testing.T) {
	var unset Pricing
	assert.InDelta(t, 0.5, unset.EffectiveCacheReadMultiplier(), 1e-12)
	assert.InDelta(t, 1.25, unset.EffectiveCacheWriteMultiplier(), 1e-12)

	set := Pricing{CacheReadMultiplier: 0.1, CacheWriteMultiplier: 2}
	assert.InDelta(t, 0.1, set.EffectiveCacheReadMultiplier(), 1e-12)
	assert.InDelta(t, 2.0, set.EffectiveCacheWriteMultiplier(), 1e-12)
}

func TestClassifierRescueOrder_StrongestFirstAndSkipsForceOnly(t *testing.T) {
	got := ClassifierRescueOrder([]string{"claude-haiku-5-5", "claude-mythos-5-2", "claude-opus-5-5", "not-a-model", "claude-sonnet-5-5"})
	if want := []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}; !slices.Equal(got, want) {
		t.Fatalf("ClassifierRescueOrder = %v, want %v", got, want)
	}
}

func TestAllPrimaryPricingKeepsRetiredModelsForEarlierTurns(t *testing.T) {
	prices := AllPrimaryPricing()
	for retired := range RetiredModels {
		_, priced := prices[retired]
		assert.True(t, priced, "%s turns already in a transcript still need a price", retired)
	}
}

func TestCurrentModelIDRedirectsEverySpellingOfARetiredModel(t *testing.T) {
	for _, spelling := range []string{"claude-fable-5-1", "claude-fable-5.1", "Claude-Fable-5-1", "anthropic/claude-fable-5.1", "claude-fable-5-1-20260101"} {
		assert.Equal(t, "claude-fable-5-2", CurrentModelID(spelling), spelling)
	}
	assert.Equal(t, "inclusionai/ling-3.2-flash", CurrentModelID("inclusionai/ling-3.0-flash"))
	assert.Equal(t, "claude-sonnet-5", CurrentModelID("claude-sonnet-5"))
}

func TestMiMoProModelsDeclareOutputCap(t *testing.T) {
	for _, id := range []string{ModelMiMoV26Pro, "xiaomi/mimo-v2.5-pro"} {
		m, ok := ByID(id)
		require.True(t, ok, id)
		assert.Equal(t, 131_072, m.MaxOutputTokens, id)
	}
}

func TestReportingTierKeepsOwnTierAndOtherwiseBorrowsTheSuccessors(t *testing.T) {
	for retired, successorID := range RetiredModels {
		successor, ok := ByID(successorID)
		require.True(t, ok, "successor %s of %s", successorID, retired)
		assert.Equal(t, successor.Tier, ReportingTier(Model{ID: retired}), "untiered retired model %s", retired)
		assert.Equal(t, TierMid, ReportingTier(Model{ID: retired, Tier: TierMid}), "retired model %s with its own tier", retired)
	}
	assert.Equal(t, TierUnknown, ReportingTier(Model{ID: "not-a-retired-model"}))
}

func TestRetiredModelsNameRoutableTieredSuccessors(t *testing.T) {
	for retired, successorID := range RetiredModels {
		successor, ok := ByID(successorID)
		require.True(t, ok, "retired model %s names successor %s, which is not a routable catalog model", retired, successorID)
		assert.NotEmpty(t, RoutableBindings(successor), "retired model %s names successor %s, which has no routable provider binding", retired, successorID)
		assert.NotContains(t, RetiredModels, successorID, "retired model %s names successor %s, which is itself retired", retired, successorID)
		assert.NotEqual(t, TierUnknown, successor.Tier, "retired model %s names successor %s, which has no tier", retired, successorID)
	}
}

// TestAnthropicContextWindowsMatchPlatformDocs pins the windows the resolver,
// compaction skip list and client headers read directly from the catalog.
// platform.claude.com/docs/en/about-claude/models/overview lists 1M for the
// 4.6-and-later Opus/Sonnet generations and 200K for Opus 4.5 and Haiku 4.5.
func TestAnthropicContextWindowsMatchPlatformDocs(t *testing.T) {
	want := map[string]int{
		ModelIDClaudeSonnet46.String(): 1_000_000,
		"claude-sonnet-5":              1_000_000,
		"claude-opus-4-6":              1_000_000,
		ModelIDClaudeOpus47.String():   1_000_000,
		ModelIDClaudeOpus48.String():   1_000_000,
		"claude-opus-4-5":              200_000,
		ModelIDClaudeHaiku45.String():  200_000,
	}
	for model, window := range want {
		assert.Equalf(t, window, ContextWindowFor(model), "%s context window", model)
	}
}

// TestExtendedContextBindingsWithoutTheBetaStayAt200K pins the per-binding
// window for routes that emit an OpenAI-spec body and never add the
// context-1m beta, so a 200K-1M prompt cannot be dispatched to them.
func TestExtendedContextBindingsWithoutTheBetaStayAt200K(t *testing.T) {
	models := []string{
		ModelIDClaudeSonnet46.String(),
		"claude-sonnet-5",
		"claude-opus-4-6",
		ModelIDClaudeOpus47.String(),
		ModelIDClaudeOpus48.String(),
	}
	for _, id := range models {
		model, ok := ByID(id)
		require.Truef(t, ok, "%s must be in the catalog", id)
		for _, binding := range model.Providers {
			if binding.Provider != providers.ProviderOpenAIGateway && binding.Provider != providers.ProviderOpenRouter {
				continue
			}
			assert.Equalf(t, 200_000, ContextWindowForBinding(id, binding.Provider),
				"%s via %s does not relay the context-1m beta", id, binding.Provider)
		}
	}
}

// TestExtendedContextFallbackCapsUnannotatedRoutes pins the fallback for routes
// the catalog does not list (custom model_aliases gateways) and the OpenAI-spec
// concentrate binding: only Anthropic-family providers inherit the 1M window.
func TestExtendedContextFallbackCapsUnannotatedRoutes(t *testing.T) {
	assert.Equal(t, 200_000, ContextWindowForBinding("claude-sonnet-5", providers.ProviderConcentrate))
	assert.Equal(t, 1_000_000, ContextWindowForBinding("claude-sonnet-5", providers.ProviderConcentrateAnthropic))
	assert.Equal(t, 200_000, ContextWindowForBinding("claude-sonnet-5", "my-custom-gateway"))
	assert.Equal(t, 1_000_000, ContextWindowForBinding("claude-opus-4-8", providers.ProviderAnthropic))
	assert.Equal(t, 1_000_000, ContextWindowForBinding("claude-opus-4-8", providers.ProviderAnthropicGateway))
}
