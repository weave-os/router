package providers

func SharedKeySurface(provider string) string {
	switch provider {
	case ProviderConcentrate:
		return ProviderConcentrateAnthropic
	default:
		return ""
	}
}
