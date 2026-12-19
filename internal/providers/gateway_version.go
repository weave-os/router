package providers

import (
	"errors"
	"net/http"
	"strings"
	"sync"
)

const versionSegment = "/v1"

type GatewayVersionMemo struct {
	preferAlternate sync.Map
}

type gatewayVersionRoute struct{ baseURL, suffix string }

func (m *GatewayVersionMemo) URLs(baseURL, suffix string) []string {
	primary := baseURL + suffix
	alt := altVersionedURL(baseURL, suffix)
	if alt == "" {
		return []string{primary}
	}
	if _, ok := m.preferAlternate.Load(gatewayVersionRoute{baseURL, suffix}); ok {
		return []string{alt, primary}
	}
	return []string{primary, alt}
}

func (m *GatewayVersionMemo) Learn(baseURL, suffix, workingURL string, probeErr error) {
	var response *UpstreamErrorResponse
	if probeErr != nil && (!errors.As(probeErr, &response) || response.Status == http.StatusNotFound) {
		return
	}
	route := gatewayVersionRoute{baseURL, suffix}
	if workingURL == baseURL+suffix {
		m.preferAlternate.Delete(route)
		return
	}
	m.preferAlternate.Store(route, struct{}{})
}

func altVersionedURL(baseURL, suffix string) string {
	root, baseVersioned := strings.CutSuffix(baseURL, versionSegment)
	suffixVersioned := strings.HasPrefix(suffix, versionSegment+"/")
	switch {
	case baseVersioned && suffixVersioned:
		return root + suffix
	case !baseVersioned && !suffixVersioned:
		return baseURL + versionSegment + suffix
	}
	return ""
}
