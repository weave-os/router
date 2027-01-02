package translate

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func TestGeminiCandidateCount_PreservesNativeRequestAndGuardsTranslation(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		nativeOnly   bool
	}{
		{"default", `"generationConfig":{}`, false},
		{"one", `"generationConfig":{"candidateCount":1}`, false},
		{"one-in-exponent-form", `"generationConfig":{"candidateCount":1e0}`, false},
		{"fraction-rounds-to-one", `"generationConfig":{"candidateCount":1.00000000000000001}`, true},
		{"two", `"generationConfig":{"candidateCount":2}`, true},
		{"snake", `"generation_config":{"candidate_count":2}`, true},
		{"mixed", `"generationConfig":{"candidate_count":2}`, true},
		{"alternate", `"generation_config":{"candidateCount":2}`, true},
		{"both-configs", `"generationConfig":{"temperature":0.2},"generation_config":{"candidateCount":2}`, true},
		{"conflicting-aliases", `"generationConfig":{"candidateCount":1,"candidate_count":2}`, true},
		{"repeated-field", `"generationConfig":{"candidateCount":1,"candidateCount":2}`, true},
		{"numeric-exponent", `"generationConfig":{"candidateCount":2e0}`, true},
		{"zero", `"generationConfig":{"candidateCount":0}`, true},
		{"null", `"generationConfig":{"candidateCount":null}`, true},
		{"non-numeric", `"generationConfig":{"candidateCount":"2"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"contents":[{"role":"user","parts":[{"text":"synthetic"}]}],` + tc.config + `}`)
			env, err := ParseGemini(body)
			require.NoError(t, err)
			native, err := env.PrepareGemini(http.Header{}, EmitOptions{TargetModel: "gemini-2.5-flash", TargetProvider: providers.ProviderGoogle})
			require.NoError(t, err)
			require.Equal(t, body, native.Body)
			opts := EmitOptions{TargetModel: "gpt-5.5", TargetProvider: providers.ProviderOpenAI}
			_, openAIErr := env.PrepareOpenAI(http.Header{}, opts)
			opts.TargetModel, opts.TargetProvider = "claude-sonnet-4-6", providers.ProviderAnthropic
			_, anthropicErr := env.PrepareAnthropic(http.Header{}, opts)
			if tc.nativeOnly {
				require.ErrorContains(t, openAIErr, "candidateCount")
				require.ErrorContains(t, anthropicErr, "candidateCount")
				return
			}
			require.NoError(t, openAIErr)
			require.NoError(t, anthropicErr)
		})
	}
}

func TestGeminiCandidateCount_PreservesGenerationConfigWhenForcingEffort(t *testing.T) {
	for _, tc := range []struct {
		name, config, countPath string
	}{
		{"canonical", `"generationConfig":{"candidateCount":2,"temperature":0.3}`, "generationConfig.candidateCount"},
		{"snake case", `"generation_config":{"candidate_count":2,"thinking_config":{"thinking_level":"high"},"temperature":0.3}`, "generationConfig.candidate_count"},
		{"snake thinking field", `"generationConfig":{"candidateCount":2,"thinking_config":{"thinking_level":"high"},"temperature":0.3}`, "generationConfig.candidateCount"},
		{"null canonical", `"generationConfig":null,"generation_config":{"candidateCount":2,"temperature":0.3}`, "generationConfig.candidateCount"},
		{"empty canonical", `"generationConfig":{},"generation_config":{"candidateCount":2,"temperature":0.3}`, "generationConfig.candidateCount"},
		{"disjoint configs", `"generationConfig":{"temperature":0.3},"generation_config":{"candidate_count":2}`, "generationConfig.candidate_count"},
		{"same count in both configs", `"generationConfig":{"candidateCount":2,"temperature":0.3},"generation_config":{"candidate_count":2,"thinkingConfig":{"thinkingLevel":"high"}}`, "generationConfig.candidateCount"},
		{"equivalent numeric count", `"generationConfig":{"candidateCount":2,"temperature":0.3},"generation_config":{"candidate_count":2.00e0}`, "generationConfig.candidateCount"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"contents":[],` + tc.config + `}`)
			env, err := ParseGemini(body)
			require.NoError(t, err)
			prep, err := env.PrepareGemini(nil, EmitOptions{
				TargetModel: "gemini-3.8-flash", TargetProvider: providers.ProviderGoogle, ForceReasoningEffort: "low",
			})
			require.NoError(t, err)
			require.EqualValues(t, 2, jsonpath.GetBytes(prep.Body, tc.countPath).Int())
			require.Equal(t, "0.3", jsonpath.GetBytes(prep.Body, "generationConfig.temperature").Raw)
			require.Equal(t, "low", jsonpath.GetBytes(prep.Body, "generationConfig.thinkingConfig.thinkingLevel").String())
			require.False(t, jsonpath.GetBytes(prep.Body, "generation_config").Exists())
			require.False(t, jsonpath.GetBytes(prep.Body, "generationConfig.thinking_config").Exists())
			if tc.countPath == "generationConfig.candidateCount" {
				require.False(t, jsonpath.GetBytes(prep.Body, "generationConfig.candidate_count").Exists())
			}
		})
	}
}

func TestGeminiCandidateCount_RejectsAmbiguousConfigWhenForcingEffort(t *testing.T) {
	for _, config := range []string{
		`"generationConfig":{"candidateCount":1},"generation_config":{"candidate_count":2}`,
		`"generationConfig":{"candidateCount":1},"generation_config":{"candidateCount":2}`,
		`"generationConfig":{},"generation_config":{"candidateCount":1,"candidate_count":2}`,
		`"generationConfig":{"candidateCount":2,"maxOutputTokens":256},"generation_config":{"max_output_tokens":512}`,
		`"generationConfig":{"responseJsonSchema":{"const":9007199254740992}},"generation_config":{"response_json_schema":{"const":9007199254740993}}`,
	} {
		env, err := ParseGemini([]byte(`{"contents":[],` + config + `}`))
		require.NoError(t, err)
		_, err = env.PrepareGemini(nil, EmitOptions{
			TargetModel: "gemini-3.8-flash", TargetProvider: providers.ProviderGoogle, ForceReasoningEffort: "low",
		})
		require.ErrorContains(t, err, "ambiguous Gemini generation config")
	}
}

func TestGeminiCandidateCount_DeduplicatesEquivalentGenerationSettings(t *testing.T) {
	const body = `{"contents":[],"generationConfig":{"maxOutputTokens":256,"responseJsonSchema":{"type":"number","enum":[0,2.00],"description":"a"}},"generation_config":{"max_output_tokens":2.56e2,"response_json_schema":{"description":"\u0061","enum":[-0,20e-1],"type":"number"}}}`
	env, err := ParseGemini([]byte(body))
	require.NoError(t, err)
	prep, err := env.PrepareGemini(nil, EmitOptions{
		TargetModel: "gemini-3.8-flash", TargetProvider: providers.ProviderGoogle, ForceReasoningEffort: "low",
	})
	require.NoError(t, err)
	config := jsonpath.GetBytes(prep.Body, "generationConfig")
	require.Equal(t, "256", config.Get("maxOutputTokens").Raw)
	require.False(t, config.Get("max_output_tokens").Exists())
	require.Equal(t, `{"type":"number","enum":[0,2.00],"description":"a"}`, config.Get("responseJsonSchema").Raw)
	require.False(t, config.Get("response_json_schema").Exists())
}

func TestGeminiCandidateCountAndCachedContentBothRequireNative(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"fixture"}]}],"cachedContent":"cachedContents/fixture","generationConfig":{"candidateCount":2}}`)
	env, err := ParseGemini(body)
	require.NoError(t, err)
	requirements := env.TranslationRequirements(router.EndpointGeminiGenerate)
	require.True(t, requirements.NativeOnly)
	require.True(t, requirements.GeminiCandidateCountRequiresNative)
	_, err = env.PrepareOpenAI(http.Header{}, EmitOptions{TargetModel: "gpt-5.5", TargetProvider: providers.ProviderOpenAI})
	require.Error(t, err)
}

func TestGeminiCandidateCount_RejectsRepeatedConfigAtParse(t *testing.T) {
	for _, config := range []string{
		`"generationConfig":{"candidateCount":1},"generationConfig":{"candidateCount":2}`,
		`"generationConfig":{"candidateCount":1},"generationConfig":{"candidateCount":2},"generation_config":{}`,
	} {
		_, err := ParseGemini([]byte(`{"contents":[],` + config + `}`))
		require.ErrorIs(t, err, ErrNotJSONObject)
		require.ErrorContains(t, err, `duplicate top-level key "generationConfig"`)
	}
}
