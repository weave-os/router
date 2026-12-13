package translate

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"weave-os/router/internal/providers"
)

func PrepareWithoutProviderModelFallback(prep providers.PreparedRequest, provider string) (providers.PreparedRequest, error) {
	family := providers.FamilyFor(provider)
	if family == providers.FamilyAnthropic {
		prep.Headers = withoutProviderFallbackBeta(prep.Headers)
	}
	if len(prep.Body) == 0 {
		return prep, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(prep.Body, &fields); err != nil || fields == nil {
		return providers.PreparedRequest{}, errors.New("prepared inference payload must be a JSON object")
	}
	for name := range fields {
		if strings.EqualFold(name, "model") && name != "model" {
			return providers.PreparedRequest{}, errors.New("prepared inference payload has an ambiguous model field")
		}
		if isProviderModelFallbackField(family, strings.ToLower(name)) {
			delete(fields, name)
		}
	}
	body, err := json.Marshal(fields)
	prep.Body = body
	return prep, err
}

func isProviderModelFallbackField(family providers.TranslationFamily, name string) bool {
	switch family {
	case providers.FamilyAnthropic:
		return name == "fallbacks"
	case providers.FamilyOpenAICompat:
		return name == "models" || name == "route"
	default:
		return false
	}
}

func withoutProviderFallbackBeta(headers http.Header) http.Header {
	const header = "Anthropic-Beta"
	values := headers.Values(header)
	if len(values) == 0 {
		return headers
	}
	beta := strings.Join(values, ",")
	filtered := joinKept(beta, func(token string) bool {
		return !strings.HasPrefix(strings.TrimSpace(token), "server-side-fallback")
	})
	if beta == filtered {
		return headers
	}
	headers = headers.Clone()
	headers.Del(header)
	if filtered != "" {
		headers.Set(header, filtered)
	}
	return headers
}
