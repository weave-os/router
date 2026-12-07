package providers

var sharedKeySurfaces = map[string]string{
	ProviderConcentrate: ProviderConcentrateAnthropic,
}

func SharedKeySurface(provider string) (string, bool) {
	surface, ok := sharedKeySurfaces[provider]
	return surface, ok
}
