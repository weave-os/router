package proxy

import "weave-os/router/internal/router/catalog"

// servedProviderPricing prices a turn by the provider binding that actually
// served it, falling back to the model's primary catalog price only when the
// served provider has no catalog binding for the model. Pricing every turn at
// Providers[0] mischarges models whose bindings differ materially by provider.
func servedProviderPricing(provider, model string) catalog.Pricing {
	if pricing, ok := catalog.PriceFor(provider, model); ok {
		return pricing
	}
	pricing, _ := catalog.PrimaryPriceFor(model)
	return pricing
}
