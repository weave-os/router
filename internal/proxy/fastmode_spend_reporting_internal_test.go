package proxy

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServedPricing_SpendReportingNamesAreNeverBilled(t *testing.T) {
	for _, model := range []string{"gpt-5.6", "gpt-image-2", "claude-haiku-4-6", "cursor:gpt-5"} {
		_, priced := servedPricing(providers.ProviderOpenAI, model, false)
		assert.False(t, priced, "%s passthrough billing must stay unpriced", model)
		_, priced = servedPricing(providers.ProviderOpenAI, model, true)
		assert.False(t, priced, "%s fast-mode passthrough billing must stay unpriced", model)
	}
	served, ok := servedPricing(providers.ProviderOpenAI, "gpt-5.6-sol", false)
	require.True(t, ok)
	want, _ := catalog.PriceFor(providers.ProviderOpenAI, "gpt-5.6-sol")
	assert.Equal(t, want, served)
}
