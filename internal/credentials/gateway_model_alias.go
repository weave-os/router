package credentials

import (
	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
)

func GatewayModelAlias(keys []*auth.ExternalAPIKey, provider, model string) (string, bool) {
	if !providers.IsGateway(provider) {
		return "", false
	}
	creds := BuildCredentialsMap(keys)[provider]
	if creds == nil || len(creds.APIKey) == 0 {
		return "", false
	}
	alias, ok := creds.ModelAliases[model]
	return alias, ok
}
