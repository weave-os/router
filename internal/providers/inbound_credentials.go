package providers

var inboundCredentialBlockedProviders = map[string]struct{}{
	ProviderConcentrateAnthropic: {},
}

func AcceptsInboundCredentials(provider string) bool {
	_, blocked := inboundCredentialBlockedProviders[provider]
	return !blocked
}
