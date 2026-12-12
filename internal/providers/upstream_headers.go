package providers

import (
	"net/http"
	"strings"
)

var strippedUpstreamHeaderPrefixes = []string{
	"Fireworks-",
	"X-Ratelimit-",
	"X-Openrouter-",
}

func ShouldStripUpstreamHeader(name string) bool {
	canon := http.CanonicalHeaderKey(name)
	if _, hop := HopByHopHeaders[canon]; hop {
		return true
	}
	for _, prefix := range strippedUpstreamHeaderPrefixes {
		if strings.HasPrefix(canon, prefix) {
			return true
		}
	}
	return false
}
