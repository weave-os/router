package credentials

import (
	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
)

func GatewayModelAliasMaps(keys []*auth.ExternalAPIKey) map[string]map[string]string {
	aliasMaps := make(map[string]map[string]string)
	for provider, creds := range BuildCredentialsMap(keys) {
		if providers.IsGateway(provider) && creds != nil && len(creds.APIKey) > 0 && len(creds.ModelAliases) > 0 {
			aliasMaps[provider] = creds.ModelAliases
		}
	}
	return aliasMaps
}
