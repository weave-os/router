package translate

import (
	"testing"

	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
)

// uncappedOutputModels lists catalog models that have neither a catalog
// MaxOutputTokens nor a modelMaxOutputTokens entry, so the OpenAI-chat and
// Gemini emit paths clamp them to defaultMaxOutputTokenCap. Each entry is
// reviewed: no provider output limit is documented in this repo for it yet.
// Remove an entry once its cap is set; add one only after confirming the 8192
// clamp is acceptable for that model.
//
// defaultAnthropicOutputTokens's adaptive floor reads modelMaxOutputTokens
// directly and is outside this invariant.
var uncappedOutputModels = map[string]struct{}{
	// Anthropic models: native Messages bindings do not go through this clamp;
	// the cap applies only on their OpenAI-chat style bindings.
	"claude-sonnet-4-5": {},
	"claude-sonnet-4-6": {},
	"claude-sonnet-5":   {},
	"claude-sonnet-5-5": {},
	"claude-opus-4-0":   {},
	"claude-opus-4-1":   {},
	"claude-opus-4-5":   {},
	"claude-opus-4-6":   {},
	"claude-opus-4-7":   {},
	"claude-opus-4-8":   {},
	"claude-opus-5":     {},
	"claude-opus-5-5":   {},
	"claude-fable-5":    {},
	"claude-fable-5-1":  {},
	"claude-fable-5-2":  {},

	"gemini-3.5-flash":                 {},
	"google/gemma-4-26b-a4b-it":        {},
	"moonshotai/kimi-k2.5":             {},
	"moonshotai/kimi-k2.6":             {},
	"moonshotai/kimi-k2.7":             {},
	"qwen/qwen3.6-35b-a3b":             {},
	"z-ai/glm-5.2":                     {},
	"mistralai/mistral-small-2603":     {},
	"qwen/qwen3-30b-a3b-instruct-2507": {},
	"qwen/qwen3-coder":                 {},
	"qwen/qwen3.5-flash-02-23":         {},
	"qwen/qwen3.7-plus":                {},
}

func uncappedCatalogModels() map[string]struct{} {
	uncapped := map[string]struct{}{}
	for _, m := range catalog.Models {
		if modelOutputTokenCap(m.ID) == 0 {
			uncapped[m.ID] = struct{}{}
		}
	}
	return uncapped
}

func TestCatalogOutputCapInvariant_DefaultClampIsAllowlisted(t *testing.T) {
	uncapped := uncappedCatalogModels()
	for id := range uncapped {
		_, ok := uncappedOutputModels[id]
		assert.Truef(t, ok, "%s falls back to the %d output-token default; set catalog MaxOutputTokens from the provider's documented limit, or add it to uncappedOutputModels after review", id, defaultMaxOutputTokenCap)
	}
	for id := range uncappedOutputModels {
		_, ok := uncapped[id]
		assert.Truef(t, ok, "%s is in uncappedOutputModels but now has an output cap or left the catalog; remove the stale entry", id)
	}
}
