package providers

func AcceptsInboundCredentials(provider string) bool {
	switch provider {
	case ProviderConcentrate, ProviderConcentrateAnthropic, ProviderNodecode, ProviderWafer, ProviderWaferAnthropic:
		return false
	default:
		return true
	}
}
