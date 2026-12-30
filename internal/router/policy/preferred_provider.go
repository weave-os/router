package policy

import "maps"

func (r *Resolver) allowedProviders(in map[string]struct{}) map[string]struct{} {
	allowed := make(map[string]struct{}, len(in))
	for provider := range in {
		if r.providerPolicy.Allows(provider) {
			allowed[provider] = struct{}{}
		}
	}
	return allowed
}

func withPreferredProvider(allowed, providerSet map[string]struct{}, preferred string) map[string]struct{} {
	if _, inSet := providerSet[preferred]; !inSet {
		return allowed
	}
	if _, present := allowed[preferred]; present {
		return allowed
	}
	out := make(map[string]struct{}, len(allowed)+1)
	maps.Copy(out, allowed)
	out[preferred] = struct{}{}
	return out
}
