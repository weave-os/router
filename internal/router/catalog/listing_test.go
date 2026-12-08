package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListingPricesEveryRowFromItsPrimaryBinding(t *testing.T) {
	t.Parallel()
	rows := Listing()
	require.NotEmpty(t, rows)
	for _, row := range rows {
		m, ok := ByID(row.Model)
		require.True(t, ok, row.Model)
		primary := m.Providers[0]
		assert.Positive(t, row.InputUSDPer1M, row.Model)
		assert.Positive(t, row.OutputUSDPer1M, row.Model)
		assert.InDelta(t, primary.Price.InputUSDPer1M, row.InputUSDPer1M, 1e-9, row.Model)
		assert.InDelta(t, primary.Price.OutputUSDPer1M, row.OutputUSDPer1M, 1e-9, row.Model)
		fastPrice, hasFastPrice := primary.FastPricing()
		if hasFastPrice {
			assert.InDelta(t, fastPrice.InputUSDPer1M, row.FastInputUSDPer1M, 1e-9, row.Model)
			assert.InDelta(t, fastPrice.OutputUSDPer1M, row.FastOutputUSDPer1M, 1e-9, row.Model)
		} else {
			assert.Zero(t, row.FastInputUSDPer1M, row.Model)
			assert.Zero(t, row.FastOutputUSDPer1M, row.Model)
		}
	}
}

func TestNewModelListingPricesTheListedProvidersBinding(t *testing.T) {
	t.Parallel()
	for _, m := range Models {
		for _, binding := range m.Providers {
			row := NewModelListing(m.ID, binding.Provider)
			assert.InDelta(t, binding.Price.InputUSDPer1M, row.InputUSDPer1M, 1e-9, "%s via %s", m.ID, binding.Provider)
			assert.InDelta(t, binding.Price.OutputUSDPer1M, row.OutputUSDPer1M, 1e-9, "%s via %s", m.ID, binding.Provider)
			fastPrice, hasFastPrice := binding.FastPricing()
			if hasFastPrice {
				assert.InDelta(t, fastPrice.InputUSDPer1M, row.FastInputUSDPer1M, 1e-9, "%s via %s", m.ID, binding.Provider)
				assert.InDelta(t, fastPrice.OutputUSDPer1M, row.FastOutputUSDPer1M, 1e-9, "%s via %s", m.ID, binding.Provider)
			} else {
				assert.Zero(t, row.FastInputUSDPer1M, "%s via %s", m.ID, binding.Provider)
				assert.Zero(t, row.FastOutputUSDPer1M, "%s via %s", m.ID, binding.Provider)
			}
		}
	}
}

func TestNewModelListingLeavesUnpricedModelsWithoutPrices(t *testing.T) {
	t.Parallel()
	row := NewModelListing("not-a-catalog-model", providers.ProviderAnthropic)
	assert.Equal(t, "not-a-catalog-model", row.Model)
	assert.Zero(t, row.InputUSDPer1M)
	assert.Zero(t, row.OutputUSDPer1M)
	assert.Zero(t, row.FastInputUSDPer1M)
	assert.Zero(t, row.FastOutputUSDPer1M)
}

func TestNewModelListingListsEveryNonGatewayServingProvider(t *testing.T) {
	t.Parallel()
	for _, m := range Models {
		row := NewModelListing(m.ID, m.PrimaryProvider())
		require.NotEmpty(t, row.Providers, m.ID)
		assert.Equal(t, m.PrimaryProvider(), row.Providers[0], m.ID)
		want := map[string]struct{}{}
		for _, binding := range m.Providers {
			if !providers.IsGateway(binding.Provider) {
				want[binding.Provider] = struct{}{}
			}
		}
		got := map[string]struct{}{}
		for _, provider := range row.Providers {
			assert.False(t, providers.IsGateway(provider), "%s lists gateway %s", m.ID, provider)
			got[provider] = struct{}{}
		}
		assert.Len(t, row.Providers, len(got), "%s lists a provider twice", m.ID)
		assert.Equal(t, want, got, m.ID)
	}
}

func TestNewModelListingListsFallbackOnlyProviders(t *testing.T) {
	t.Parallel()
	row := NewModelListing("claude-haiku-4-5", providers.ProviderAnthropic)
	assert.Contains(t, row.Providers, providers.ProviderConcentrate)
}

func TestNewModelListingKeepsTheListedProviderForUnknownModels(t *testing.T) {
	t.Parallel()
	row := NewModelListing("not-a-catalog-model", providers.ProviderAnthropic)
	assert.Equal(t, []string{providers.ProviderAnthropic}, row.Providers)
}
