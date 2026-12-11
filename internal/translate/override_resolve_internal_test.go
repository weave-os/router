package translate

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveOpenAIOverridesReusesCachedImageStats(t *testing.T) {
	opts := EmitOptions{TargetModel: "gpt-4.1"}
	body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + strings.Repeat("A", 4000) + `"}}]}]}`)
	env, err := ParseOpenAI(body)
	require.NoError(t, err)
	model, err := newObjectModel(env.body)
	require.NoError(t, err)
	env.ImageCount()
	ptr := env.stats.Load()
	require.NotNil(t, ptr)
	ov := resolveOpenAIOverrides(model, env, opts)
	require.Equal(t, "max_tokens", ov.DefaultMaxTokensKey)
	assert.Same(t, ptr, env.stats.Load(), "resolveOpenAIOverrides must reuse the cached stats without rescanning")
	imgBytes, imgCount := env.base64ImageStats()
	require.Equal(t, 1, imgCount)
	require.Equal(t, defaultOutputTokensForPrompt(opts, densePromptTokens(len(env.body), imgBytes, imgCount)), ov.DefaultMaxTokensValue)

	sentinel := &bodyStats{imageBytes: 80000, imageB64Count: 5}
	env.stats.Store(sentinel)
	ovSentinel := resolveOpenAIOverrides(model, env, opts)
	assert.Same(t, sentinel, env.stats.Load(), "a cached sentinel must be reused without rescanning env.body")
	sentinelBytes, sentinelCount := env.base64ImageStats()
	require.Equal(t, 80000, sentinelBytes)
	require.Equal(t, 5, sentinelCount)
	require.Equal(t, defaultOutputTokensForPrompt(opts, densePromptTokens(len(env.body), sentinelBytes, sentinelCount)), ovSentinel.DefaultMaxTokensValue)

	small := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	env.setBody(small)
	assert.Nil(t, env.stats.Load(), "a body mutation clears the cached stats")
	model2, err := newObjectModel(env.body)
	require.NoError(t, err)
	ov2 := resolveOpenAIOverrides(model2, env, opts)
	imgBytes2, imgCount2 := env.base64ImageStats()
	require.Equal(t, 0, imgCount2)
	require.Equal(t, defaultOutputTokensForPrompt(opts, densePromptTokens(len(env.body), imgBytes2, imgCount2)), ov2.DefaultMaxTokensValue)
	require.NotEqual(t, imgBytes, imgBytes2, "a body mutation must invalidate the cached image stats")
}

func TestResolveOpenAIOverridesCompatRejectedKeys(t *testing.T) {
	model, err := newObjectModel([]byte(`{"model":"gpt-5.5","presence_penalty":1,"frequency_penalty":1,"stop":["x"]}`))
	require.NoError(t, err)
	reasoningOpts := EmitOptions{TargetModel: "gpt-5.5", Capabilities: router.Lookup("gpt-5.5")}
	ov := resolveOpenAIOverrides(model, &RequestEnvelope{}, reasoningOpts)
	assert.Contains(t, ov.DeleteKeys, "presence_penalty")
	assert.Contains(t, ov.DeleteKeys, "frequency_penalty")
	assert.Contains(t, ov.DeleteKeys, "stop")
}

func TestHasNonEmptyToolsEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"missing key", `{"model":"m"}`, false},
		{"empty array", `{"tools":[]}`, false},
		{"whitespace array", `{"tools":[  ]}`, false},
		{"newline array", "{\"tools\":[\n  ]}", false},
		{"non-array object", `{"tools":{"a":1}}`, false},
		{"non-array string", `{"tools":"x"}`, false},
		{"non-array number", `{"tools":5}`, false},
		{"malformed", `{"tools":[`, false},
		{"one tool", `{"tools":[{"name":"Read"}]}`, true},
		{"several tools", `{"tools":[{"name":"Read"},{"name":"Write"}]}`, true},
		{"one numeric element", `{"tools":[1]}`, true},
		{"one string element", `{"tools":["x"]}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hasNonEmptyTools([]byte(tc.body))
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.want, rawIsNonEmptyArray(rawTopLevelTools([]byte(tc.body))))
		})
	}
}

func TestRawIsNonEmptyArrayMalformed(t *testing.T) {
	assert.False(t, rawIsNonEmptyArray(nil))
	assert.False(t, rawIsNonEmptyArray([]byte("{}")))
	assert.False(t, rawIsNonEmptyArray([]byte("[")))
	assert.False(t, rawIsNonEmptyArray([]byte("[]")))
	assert.False(t, rawIsNonEmptyArray([]byte("[ ]")))
	assert.True(t, rawIsNonEmptyArray([]byte("[1]")))
	assert.True(t, rawIsNonEmptyArray([]byte("[[1]]")))
}

func TestObjectModelHasNonEmptyArray(t *testing.T) {
	model, err := newObjectModel([]byte(`{"tools":[{"name":"Read"}],"notes":[]}`))
	require.NoError(t, err)
	assert.True(t, model.hasNonEmptyArray("tools"))
	assert.False(t, model.hasNonEmptyArray("notes"))
	assert.False(t, model.hasNonEmptyArray("absent"))
	assert.True(t, model.has("tools"))
	assert.False(t, model.has("absent"))
}

func TestApplyOverridesWithModelMatchesWrapper(t *testing.T) {
	bodies := []string{
		`{"model":"m","max_tokens":1024,"messages":[]}`,
		`{"model":"m","thinking":{"type":"adaptive"},"tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"tool_use","id":"call_a__thought__AA","name":"Read","input":{}}]}]}`,
		`{"model":"m","output_config":{"format":{"type":"json_schema"},"effort":"xhigh"},"stream":true,"stream_options":{"x":1}}`,
	}
	overrides := []EmitOverrides{
		{},
		{Model: "claude-opus-4-5", SanitizeAnthropicToolSchemas: true, SanitizeToolUseIDs: true, StripUnsignedThinkingBlocks: true},
		{RewriteThinkingAdaptive: true, OutputConfigEffort: "low", InjectStreamUsage: true, StripOutputConfigFormat: true},
		{DeleteKeys: []string{"tools", "messages", "model"}},
	}
	for bi, body := range bodies {
		for oi, ov := range overrides {
			t.Run(fmt.Sprintf("body%d/ov%d", bi, oi), func(t *testing.T) {
				wrapper, err := applyOverrides([]byte(body), ov)
				require.NoError(t, err)
				model, err := newObjectModel([]byte(body))
				require.NoError(t, err)
				shared, err := applyOverridesWithModel([]byte(body), model, ov)
				require.NoError(t, err)
				assert.Equal(t, string(wrapper), string(shared))
			})
		}
	}
}

func TestSameFormatAnthropicThinkingModesPreserved(t *testing.T) {
	cases := []struct {
		name       string
		model      string
		body       string
		wantThink  bool
		wantType   string
		wantEffort bool
	}{
		{"adaptive to non-adaptive target deletes thinking", "claude-sonnet-4-5", `{"model":"claude-opus-4-8","thinking":{"type":"adaptive"},"max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`, false, "", false},
		{"enabled upconverts to adaptive", "claude-opus-4-8", `{"model":"m","thinking":{"type":"enabled","budget_tokens":4096},"max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`, true, "adaptive", true},
		{"disabled kept for extended-thinking target", "claude-opus-4-5", `{"model":"m","thinking":{"type":"disabled"},"max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`, true, "disabled", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := ParseAnthropic([]byte(tc.body))
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, EmitOptions{TargetModel: tc.model, Capabilities: router.Lookup(tc.model)})
			require.NoError(t, err)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal(prep.Body, &decoded))
			thinking, hasThinking := decoded["thinking"]
			assert.Equal(t, tc.wantThink, hasThinking)
			gotType := ""
			if thinkingMap, ok := thinking.(map[string]any); ok {
				gotType, _ = thinkingMap["type"].(string)
			}
			assert.Equal(t, tc.wantType, gotType)
			outputConfig, _ := decoded["output_config"].(map[string]any)
			if tc.wantEffort {
				assert.Equal(t, effortLow, outputConfig["effort"])
			} else {
				assert.NotContains(t, outputConfig, "effort")
			}
		})
	}
}

func TestSameFormatAnthropicStripsThinkingHistory(t *testing.T) {
	body := []byte(`{"model":"m","max_tokens":1024,"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"secret","signature":"sig"},{"type":"text","text":"done"}]},{"role":"user","content":"next"}]}`)
	env, err := ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, EmitOptions{TargetModel: "claude-opus-4-8", Capabilities: router.Lookup("claude-opus-4-8"), StripThinkingHistory: true})
	require.NoError(t, err)
	assert.NotContains(t, string(prep.Body), "secret")
}

func TestSameFormatPassthroughScrubsFields(t *testing.T) {
	body := []byte(`{"model":"claude-opus-4-8","max_tokens":1024,"thinking":{"type":"adaptive"},"effort":"high","context_management":{"x":1},"output_config":{"effort":"low"},"messages":[{"role":"user","content":"hi"}]}`)
	env, err := ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropicPassthrough(http.Header{})
	require.NoError(t, err)
	for _, key := range []string{"thinking", "effort", "context_management", "output_config"} {
		assert.NotContains(t, string(prep.Body), "\""+key+"\"", "passthrough must scrub %s", key)
	}
}
