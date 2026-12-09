package analytics

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPriceBook_IncludesSpendReportingModels(t *testing.T) {
	byID := map[string]ModelPrice{}
	models, err := PriceBook()
	require.NoError(t, err)
	for _, m := range models {
		byID[m.ID] = m
	}
	image, ok := byID["gpt-image-2"]
	require.True(t, ok, "the price book must carry spend-reporting models")
	require.Len(t, image.Providers, 1)
	assert.InDelta(t, 5.00, image.Providers[0].InputUSDPer1M, 1e-9)
	assert.InDelta(t, 10.00, image.Providers[0].OutputUSDPer1M, 1e-9)
	assert.Equal(t, 128_000, image.ContextWindow)
	assert.Contains(t, byID, "gpt-5.6")
}

func TestPriceBook_GivesRetiredModelsTheirSuccessorTier(t *testing.T) {
	models, err := PriceBook()
	require.NoError(t, err)
	tiers := map[string]string{}
	for _, m := range models {
		tiers[m.ID] = m.Tier
	}
	assert.Equal(t, "high", tiers["claude-fable-5-1"])
	assert.Equal(t, "low", tiers["inclusionai/ling-3.0-flash"])
}

func TestPriceBook_SerializesEveryLongContextStep(t *testing.T) {
	var qwen ModelPrice
	models, err := PriceBook()
	require.NoError(t, err)
	for _, m := range models {
		if m.ID == "qwen/qwen3.7-max" {
			qwen = m
		}
	}
	require.Len(t, qwen.Providers, 1)
	long := qwen.Providers[0].LongContext
	require.NotNil(t, long)
	assert.Equal(t, 32_000, long.ThresholdTokens)
	assert.InDelta(t, 5.00, long.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 15.00, long.OutputUSDPer1M, 1e-9)
	require.NotNil(t, long.Above)
	assert.Equal(t, 128_000, long.Above.ThresholdTokens)
	assert.InDelta(t, 6.25, long.Above.InputUSDPer1M, 1e-9)
	assert.InDelta(t, 18.50, long.Above.OutputUSDPer1M, 1e-9)
	assert.Nil(t, long.Above.Above)

	encoded, err := json.Marshal(qwen.Providers[0])
	require.NoError(t, err)
	var decoded struct {
		LongContext struct {
			Above struct {
				ThresholdTokens int     `json:"threshold_tokens"`
				InputUSDPer1M   float64 `json:"input_usd_per_1m"`
			} `json:"above"`
		} `json:"long_context"`
	}
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, 128_000, decoded.LongContext.Above.ThresholdTokens)
	assert.InDelta(t, 6.25, decoded.LongContext.Above.InputUSDPer1M, 1e-9)
}
