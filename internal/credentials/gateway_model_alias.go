package credentials

import (
	"sort"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func GatewayModelAlias(keys []*auth.ExternalAPIKey, provider, model string) (string, bool) {
	creds, ok := usableGatewayCredentials(BuildCredentialsMap(keys), provider)
	if !ok {
		return "", false
	}
	alias, ok := creds.ModelAliases[model]
	return alias, ok
}

func GatewayModelAliasMaps(keys []*auth.ExternalAPIKey) []map[string]string {
	byProvider := BuildCredentialsMap(keys)
	gateways := make([]string, 0, len(byProvider))
	for provider := range byProvider {
		gateways = append(gateways, provider)
	}
	sort.Strings(gateways)
	aliasMaps := make([]map[string]string, 0, len(gateways))
	for _, provider := range gateways {
		if creds, ok := usableGatewayCredentials(byProvider, provider); ok && len(creds.ModelAliases) > 0 {
			aliasMaps = append(aliasMaps, creds.ModelAliases)
		}
	}
	return aliasMaps
}

func usableGatewayCredentials(byProvider map[string]*requestcontext.Credentials, provider string) (*requestcontext.Credentials, bool) {
	creds := byProvider[provider]
	if !providers.IsGateway(provider) || creds == nil || len(creds.APIKey) == 0 {
		return nil, false
	}
	return creds, true
}
