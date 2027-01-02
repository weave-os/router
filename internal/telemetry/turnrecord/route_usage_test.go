package turnrecord

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
)

func TestBuildRouteUsageParamsRequiresSupportedCompactEffort(t *testing.T) {
	for name, compact := range map[string]string{"legacy decision": "", "unsupported level": "xhigh"} {
		t.Run(name, func(t *testing.T) {
			payload, err := MarshalRouteUsageTelemetry(RouteUsageTelemetry{
				RequestID: "test", EffortSelected: "high", EffortSent: "high", EffortSource: "arm", CompactEffort: compact,
			})
			require.NoError(t, err)
			params, fields, ok := BuildRouteUsageParams(RouteUsageParamsInput{
				InstallationID: uuid.New(), OriginalBinding: true, TelemetryPayload: payload,
				ServedProvider: providers.ProviderAnthropic,
				Usage:          sessionpin.Usage{ServedModel: "claude-sonnet-4-6:high"},
			})
			require.True(t, ok)
			assert.Empty(t, fields.RecommendedEffort)
			assert.Equal(t, "high", params.EffortSent)
			assert.Equal(t, "arm", params.EffortSource)
		})
	}
}

func TestBuildRouteUsageParamsUsesServedProviderPricing(t *testing.T) {
	const model = "qwen/qwen3-coder-next"
	primary, ok := catalog.PrimaryPriceFor(model)
	require.True(t, ok)
	openrouterPrice, ok := catalog.PriceFor(providers.ProviderOpenRouter, model)
	require.True(t, ok)
	require.NotEqual(t, primary.InputUSDPer1M, openrouterPrice.InputUSDPer1M)

	payload, err := MarshalRouteUsageTelemetry(RouteUsageTelemetry{
		RequestID:      "req_provider_pricing",
		RequestedModel: "weave-auto",
		BaselineModel:  model,
	})
	require.NoError(t, err)

	now := time.Unix(1700000000, 0).UTC()
	params, _, ok := BuildRouteUsageParams(RouteUsageParamsInput{
		InstallationID:   uuid.New(),
		ServedProvider:   providers.ProviderOpenRouter,
		DecidedAt:        now,
		Now:              now.Add(100 * time.Millisecond),
		TelemetryPayload: payload,
		Usage: sessionpin.Usage{
			ServedModel:  model,
			InputTokens:  1_000_000,
			OutputTokens: 1_000_000,
		},
	})
	require.True(t, ok)

	wantIn := catalog.EffectiveInputCost(1_000_000, 0, 0, openrouterPrice, providers.ProviderOpenRouter, catalog.UsageModifiers{})
	wantOut := catalog.EffectiveOutputCost(1_000_000, 1_000_000, openrouterPrice, catalog.UsageModifiers{})
	assert.InDelta(t, wantIn, params.ActualInputCostUSD, 1e-9)
	assert.InDelta(t, wantOut, params.ActualOutputCostUSD, 1e-9)
}
