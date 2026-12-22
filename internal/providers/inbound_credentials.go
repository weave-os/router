package providers

func AcceptsInboundCredentials(provider string) bool {
	switch provider {
	case ProviderConcentrate, ProviderConcentrateAnthropic, ProviderWafer, ProviderWaferAnthropic:
		return false
	default:
		return true
	}
}
