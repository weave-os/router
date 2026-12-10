package turnrecord_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/telemetry/turnrecord"
)

func TestBuildRouteUsageParamsPricesByServedProvider(t *testing.T) {
	payload, err := turnrecord.MarshalRouteUsageTelemetry(turnrecord.RouteUsageTelemetry{
		RequestID:            "req-route-usage-1",
		RequestedModel:       "deepseek/deepseek-v4-flash",
		BaselineModel:        "deepseek/deepseek-v4-flash",
		DecisionReason:       "hmm_policy",
		RouteLatencyMs:       3,
		EstimatedInputTokens: 4000,
	})
	require.NoError(t, err)

	now := time.Now()
	in := turnrecord.RouteUsageParamsInput{
		InstallationID:   uuid.New(),
		Strategy:         "hmm_policy",
		ServedProvider:   providers.ProviderWafer,
		DecidedAt:        now,
		Now:              now,
		TelemetryPayload: payload,
		Usage: sessionpin.Usage{
			InputTokens:       4000,
			CachedWriteTokens: 1200,
			CachedReadTokens:  9000,
			OutputTokens:      700,
			ServedModel:       "deepseek/deepseek-v4-flash",
		},
	}

	servedPricing, ok := catalog.PriceFor(in.ServedProvider, "deepseek/deepseek-v4-flash")
	require.True(t, ok, "the served provider must have a priced binding for the fixture model")
	primaryPricing, ok := catalog.PrimaryPriceFor("deepseek/deepseek-v4-flash")
	require.True(t, ok)
	require.NotEqual(t, primaryPricing.InputUSDPer1M, servedPricing.InputUSDPer1M,
		"fixture needs divergent binding prices so primary pricing cannot pass by coincidence")

	params, ok := turnrecord.BuildRouteUsageParams(in)
	require.True(t, ok)

	mods := catalog.UsageModifiers{}
	wantInput := catalog.EffectiveInputCost(in.Usage.InputTokens, in.Usage.CachedWriteTokens, in.Usage.CachedReadTokens, servedPricing, in.ServedProvider, mods)
	wantOutput := catalog.EffectiveOutputCost(catalog.PromptTokens(in.Usage.InputTokens, in.Usage.CachedWriteTokens, in.Usage.CachedReadTokens, in.ServedProvider), in.Usage.OutputTokens, servedPricing, mods)
	assert.InDelta(t, wantInput, params.ActualInputCostUSD, 1e-12,
		"route-usage actual cost must price at the served provider's binding, not the primary binding")
	assert.InDelta(t, wantOutput, params.ActualOutputCostUSD, 1e-12)
	assert.Equal(t, providers.ProviderWafer, params.DecisionProvider)
}
