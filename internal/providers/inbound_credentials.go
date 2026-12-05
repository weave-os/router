package providers

func AcceptsInboundCredentials(provider string) bool {
	return provider != ProviderConcentrate && provider != ProviderConcentrateAnthropic
}
