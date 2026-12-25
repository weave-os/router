package policy

import "maps"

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
