package providers

const ProviderMakora = "makora"

func IsRetired(provider string) bool {
	return provider == ProviderMakora
}
