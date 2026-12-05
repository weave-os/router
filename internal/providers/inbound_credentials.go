package providers

func AcceptsInboundCredentials(provider string) bool {
	return provider != ProviderConcentrateAnthropic
}
