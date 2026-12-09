package catalog

import "weave-os/router/internal/providers"

func IsSharedBinding(provider string) bool {
	return provider != "" && !providers.IsGateway(provider)
}
