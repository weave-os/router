package proxy

import (
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func routeDecisionEffort(body []byte, caps router.ModelSpec, resolved string) string {
	if resolved != "" {
		return resolved
	}
	requested := router.CanonicalizeEffort(gjson.GetBytes(body, "output_config.effort").String())
	if !router.IsValidEffort(requested) {
		return ""
	}
	return translate.ClampReasoningLevel(caps, requested)
}
