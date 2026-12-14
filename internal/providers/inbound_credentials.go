package providers

func AcceptsInboundCredentials(provider string) bool {
	switch provider {
	case ProviderInferenceNet, ProviderConcentrate, ProviderConcentrateAnthropic, ProviderWafer, ProviderWaferAnthropic:
		return false
	default:
		return true
	}
}
