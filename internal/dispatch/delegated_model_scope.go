package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

var ErrDelegatedModelNotAllowed = errors.New("model not allowed by delegated session token")

func prepareDelegatedModelAttempt(ctx context.Context, decision router.Decision, prep providers.PreparedRequest) (providers.PreparedRequest, error) {
	if auth.DelegatedModelScopeFrom(ctx) == nil {
		return prep, nil
	}
	if !auth.DelegatedModelAllowed(ctx, decision.Model) {
		return providers.PreparedRequest{}, ErrDelegatedModelNotAllowed
	}
	body, err := scopedUpstreamBody(decision, prep.Body)
	if err != nil {
		return providers.PreparedRequest{}, err
	}
	prep.Body = body
	prep.Headers = withoutProviderFallbackBeta(prep.Headers)
	return prep, nil
}

func checkDelegatedModelPassthrough(ctx context.Context) error {
	if auth.DelegatedModelScopeFrom(ctx) != nil {
		return ErrDelegatedModelNotAllowed
	}
	return nil
}

func scopedUpstreamBody(decision router.Decision, body []byte) ([]byte, error) {
	if len(body) == 0 {
		return body, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, ErrTargetMismatch
	}
	if raw, present := fields["model"]; present {
		var model string
		if err := json.Unmarshal(raw, &model); err != nil || !scopedWireModelMatches(decision, model) {
			return nil, ErrTargetMismatch
		}
	}
	for name := range fields {
		switch strings.ToLower(name) {
		case "fallbacks", "models", "route":
			delete(fields, name)
		case "model":
			if name != "model" {
				return nil, ErrTargetMismatch
			}
		}
	}
	return json.Marshal(fields)
}

func scopedWireModelMatches(decision router.Decision, model string) bool {
	if model == decision.Model {
		return true
	}
	catalogModel, ok := catalog.ByID(decision.Model)
	if model == "" || !ok {
		return false
	}
	for _, binding := range catalog.ForceServableBindings(catalogModel) {
		if binding.Provider == decision.Provider && binding.UpstreamID == model {
			return true
		}
	}
	return false
}

func withoutProviderFallbackBeta(headers http.Header) http.Header {
	const header = "Anthropic-Beta"
	var kept []string
	removed := false
	for _, value := range headers.Values(header) {
		for _, token := range strings.Split(value, ",") {
			if strings.HasPrefix(strings.TrimSpace(token), "server-side-fallback") {
				removed = true
				continue
			}
			kept = append(kept, token)
		}
	}
	if !removed {
		return headers
	}
	headers = headers.Clone()
	headers.Del(header)
	if len(kept) > 0 {
		headers.Set(header, strings.Join(kept, ","))
	}
	return headers
}
