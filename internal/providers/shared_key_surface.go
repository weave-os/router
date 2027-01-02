package providers

func SharedKeySurface(provider string) string {
	switch provider {
	case ProviderConcentrate:
		return ProviderConcentrateAnthropic
	case ProviderScenepond:
		return ProviderScenepondAnthropic
	default:
		return ""
	}
}
