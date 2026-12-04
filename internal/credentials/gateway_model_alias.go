package credentials

import (
	"sort"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func GatewayModelAlias(keys []*auth.ExternalAPIKey, provider, model string, resolve auth.ModelNameResolver) (string, bool) {
	creds, ok := usableGatewayCredentials(BuildCredentialsMap(keys), provider)
	if !ok {
		return "", false
	}
	alias, ok := returnableGatewayNames(creds.ModelAliases, resolve)[model]
	return alias, ok
}

func GatewayModelAliasMaps(keys []*auth.ExternalAPIKey, resolve auth.ModelNameResolver) []map[string]string {
	byProvider := BuildCredentialsMap(keys)
	gateways := make([]string, 0, len(byProvider))
	for provider := range byProvider {
		gateways = append(gateways, provider)
	}
	sort.Strings(gateways)
	aliasMaps := make([]map[string]string, 0, len(gateways))
	for _, provider := range gateways {
		creds, ok := usableGatewayCredentials(byProvider, provider)
		if !ok {
			continue
		}
		if names := returnableGatewayNames(creds.ModelAliases, resolve); len(names) > 0 {
			aliasMaps = append(aliasMaps, names)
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

func returnableGatewayNames(aliases map[string]string, resolve auth.ModelNameResolver) map[string]string {
	modelsPerName := make(map[string]int, len(aliases))
	for _, alias := range aliases {
		modelsPerName[strings.TrimSpace(alias)]++
	}
	names := make(map[string]string, len(aliases))
	for model, alias := range aliases {
		if modelsPerName[strings.TrimSpace(alias)] > 1 {
			continue
		}
		if catalogID, known := resolve(alias); known && catalogID != model {
			continue
		}
		names[model] = alias
	}
	return names
}
