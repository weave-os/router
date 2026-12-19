package translate

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: a reasoning model with no catalog MaxOutputTokens and no
// modelMaxOutputTokens entry fell back to the 8192 default, so a Claude Code
// request asking for 32000 was clamped and spent the whole budget reasoning.
func TestAnthropicToOpenAIChat_CatalogOutputCapNotDefaultClamped(t *testing.T) {
	cases := []struct {
		model     string
		provider  string
		requested int
		want      int
	}{
		{"xiaomi/mimo-v2.6-pro", providers.ProviderDeepInfra, 32_000, 32_000},
		{"xiaomi/mimo-v2.5-pro", providers.ProviderOpenRouter, 32_000, 32_000},
		{"z-ai/glm-5.2", providers.ProviderTogether, 32_000, 32_000},
		{"z-ai/glm-5.2", providers.ProviderFireworks, 131_072, 131_072},
		{"z-ai/glm-5.2", providers.ProviderConcentrate, 131_073, 131_072},
	}
	for _, tc := range cases {
		t.Run(tc.model+"/"+tc.provider, func(t *testing.T) {
			body := fmt.Appendf(nil, `{"model":"claude-sonnet-4-5","max_tokens":%d,"messages":[{"role":"user","content":"hi"}]}`, tc.requested)
			env, err := ParseAnthropic(body)
			require.NoError(t, err)
			opts := EmitOptions{
				TargetModel:    tc.model,
				TargetProvider: tc.provider,
				Capabilities:   router.Lookup(tc.model),
			}
			prep, err := env.PrepareOpenAI(http.Header{}, opts)
			require.NoError(t, err)
			var out map[string]any
			require.NoError(t, json.Unmarshal(prep.Body, &out))
			reasoning := opts.Capabilities.Supports(router.CapReasoning)
			key, absentKey := "max_tokens", "max_completion_tokens"
			if reasoning {
				key, absentKey = absentKey, key
			}
			assert.InDelta(t, float64(tc.want), out[key], 0, key)
			assert.NotContains(t, out, absentKey)
		})
	}
}

func TestMiniMaxM4TranslatedOutputBudget(t *testing.T) {
	const model = "minimax/minimax-m4"
	for _, requested := range []int{200000, 262144, 262145} {
		body, err := json.Marshal(map[string]any{
			"model": model, "max_tokens": requested,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		require.NoError(t, err)
		env, err := ParseAnthropic(body)
		require.NoError(t, err)
		opts := EmitOptions{TargetModel: model, TargetProvider: providers.ProviderMiniMax, Capabilities: router.Lookup(model)}
		prep, err := env.PrepareOpenAI(http.Header{}, opts)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(prep.Body, &out))
		key := "max_tokens"
		if opts.Capabilities.Supports(router.CapReasoning) {
			key = "max_completion_tokens"
		}
		require.EqualValues(t, min(requested, 262144), out[key], "requested %d", requested)
	}
}

func TestGemma4GoogleOutputBudget(t *testing.T) {
	const model = "google/gemma-4-26b-a4b-it"
	for _, tc := range []struct {
		requested int
		want      int
	}{
		{requested: 32768, want: 32768},
		{requested: 32769, want: 32768},
	} {
		body, err := json.Marshal(map[string]any{
			"model": model, "max_tokens": tc.requested,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		require.NoError(t, err)
		env, err := ParseAnthropic(body)
		require.NoError(t, err)
		opts := EmitOptions{TargetModel: model, TargetProvider: providers.ProviderGoogle, Capabilities: router.Lookup(model)}
		prep, err := env.PrepareGemini(http.Header{}, opts)
		require.NoError(t, err)
		var out struct {
			GenerationConfig struct {
				MaxOutputTokens int `json:"maxOutputTokens"`
			} `json:"generationConfig"`
		}
		require.NoError(t, json.Unmarshal(prep.Body, &out))
		require.Equal(t, tc.want, out.GenerationConfig.MaxOutputTokens, "requested %d", tc.requested)
	}
}

func TestAnthropicAdaptiveDefaultUsesBindingOutputCap(t *testing.T) {
	const model = "google/gemma-4-26b-a4b-it"
	capabilities := router.NewSpecWithReasoning(router.ReasoningCapabilities{Levels: []string{"low", "medium", "high"}, AlwaysOn: true}, router.CapAdaptiveThinking)
	require.EqualValues(t, 32_768, defaultAnthropicOutputTokens(model, providers.ProviderGoogle, capabilities))
	require.EqualValues(t, 16_384, defaultAnthropicOutputTokens(model, providers.ProviderConcentrate, capabilities))
}

func TestGemma4ConcentrateOutputBudget(t *testing.T) {
	const model = "google/gemma-4-26b-a4b-it"
	for _, requested := range []int{16384, 16385, 32768} {
		body, err := json.Marshal(map[string]any{
			"model": model, "max_tokens": requested,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		require.NoError(t, err)
		env, err := ParseAnthropic(body)
		require.NoError(t, err)
		opts := EmitOptions{TargetModel: model, TargetProvider: providers.ProviderConcentrate, Capabilities: router.Lookup(model)}
		prep, err := env.PrepareOpenAI(http.Header{}, opts)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(prep.Body, &out))
		key := "max_tokens"
		if opts.Capabilities.Supports(router.CapReasoning) {
			key = "max_completion_tokens"
		}
		require.EqualValues(t, 16384, out[key], "requested %d", requested)
	}
}
