package translate

import (
	"fmt"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/providers"
)

const fastModeBeta = "fast-mode-2026-02-01"

const openAIPriorityServiceTier = "priority"

func ApplyOpenAIFastMode(body []byte, opts EmitOptions) ([]byte, error) {
	if opts.TargetProvider != providers.ProviderOpenAI {
		return body, nil
	}
	if !opts.FastMode {
		if jsonpath.GetBytes(body, "service_tier").String() != openAIPriorityServiceTier {
			return body, nil
		}
		out, err := jsonpath.DeleteBytes(body, "service_tier")
		if err != nil {
			return nil, fmt.Errorf("strip service_tier: %w", err)
		}
		return out, nil
	}
	out, err := jsonpath.SetBytes(body, "service_tier", openAIPriorityServiceTier)
	if err != nil {
		return nil, fmt.Errorf("set service_tier: %w", err)
	}
	return out, nil
}

func applyAnthropicFastMode(body []byte, opts EmitOptions) ([]byte, error) {
	if !opts.FastMode || opts.TargetProvider != providers.ProviderAnthropic {
		return body, nil
	}
	out, err := jsonpath.SetBytes(body, "speed", "fast")
	if err != nil {
		return nil, fmt.Errorf("set speed: %w", err)
	}
	return out, nil
}
