package analytics

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPriceBook_IncludesSpendReportingModels(t *testing.T) {
	byID := map[string]ModelPrice{}
	for _, m := range PriceBook() {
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
