package translate

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/jsonpath"
)

func TestValidateJSONObjectRootFromFirstNonWhitespaceByte(t *testing.T) {
	require.NoError(t, ValidateJSONObject([]byte("{\n\t\"a\":1}")), "object with leading whitespace is accepted")
	require.NoError(t, ValidateJSONObject([]byte("{\"a\":1}")))

	for _, body := range []string{"[1,2]", `"text"`, "12", "true", "null", "  [1]"} {
		err := ValidateJSONObject([]byte(body))
		require.ErrorIs(t, err, ErrNotJSONObject, "non-object root %s must be rejected", body)
	}
	require.ErrorIs(t, ValidateJSONObject([]byte("{")), ErrNotJSONObject, "invalid JSON is rejected")
	require.ErrorIs(t, ValidateJSONObject([]byte("   ")), ErrNotJSONObject, "whitespace-only body is rejected")
}

func TestBodyStatsInvalidatedOnMutation(t *testing.T) {
	withoutImage := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)
	withImage := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` + strings.Repeat("A", 4096) + `"}}]}]}`)

	e := &RequestEnvelope{body: withoutImage, format: FormatAnthropic}
	before := e.ContextOverflowTokenEstimate()
	require.Equal(t, before, e.ContextOverflowTokenEstimate(), "repeated estimates reuse the cached statistics")

	e.setBody(withImage)
	after := e.ContextOverflowTokenEstimate()
	assert.Greater(t, after, before, "statistics must be recomputed after the body mutates")

	rebuilt := &RequestEnvelope{body: withImage, format: FormatAnthropic}
	assert.Equal(t, rebuilt.ContextOverflowTokenEstimate(), after, "a fresh envelope computes the same estimate")
}

func TestApplyOverridesCopiesLargeBodyOnce(t *testing.T) {
	body := syntheticOverrideBody(500 << 10)
	ov := EmitOverrides{
		Model:                  "claude-sonnet-4-5",
		DeleteKeys:             []string{"temperature", "top_p", "thinking"},
		SetMaxCompletionTokens: int64Pointer(4096),
		InjectStreamUsage:      true,
	}
	_, err := applyOverrides(body, ov)
	require.NoError(t, err)

	perOp := allocatedBytesPerOverrideRun(t, body, ov, 5)
	assert.Less(t, perOp, float64(len(body))*2,
		"applying %d overrides must not copy the body once per mutation", 3+len(ov.DeleteKeys))
}

func TestApplyOverridesMatchesSequentialSjson(t *testing.T) {
	bodies := map[string][]byte{
		"anthropic": []byte(`{
			"model": "claude-opus-4-7",
			"max_tokens": 64000,
			"temperature": 0.4,
			"top_p": 0.9,
			"stream": true,
			"stream_options": {"include_usage": false},
			"thinking": {"type": "enabled", "budget_tokens": 2048},
			"effort": "xhigh",
			"output_config": {"effort": "xhigh", "format": {"type": "json_schema"}},
			"tool_choice": {"type": "any", "disable_parallel_tool_use": true},
			"tools": [{"name": "Read", "input_schema": {"type": "object", "properties": {"path": {"type": "string"}}}}],
			"messages": [
				{"role": "assistant", "content": [
					{"type": "thinking", "signature": "", "thinking": "hmm"},
					{"type": "tool_use", "id": "functions.Grep:11", "name": "Grep", "input": {}, "thought_signature": "sig"}
				]},
				{"role": "user", "content": [
					{"type": "tool_result", "tool_use_id": "functions.Grep:11", "content": "results"}
				]}
			]
		}`),
		"minimal":   []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
		"empty":     []byte(`{}`),
		"formatted": []byte("{\n  \"model\": \"m\" ,\n  \"messages\": []\n}"),
	}
	overrides := map[string]EmitOverrides{
		"noop": {},
		"anthropic-target": {
			Model:                            "claude-sonnet-4-5",
			SanitizeToolUseIDs:               true,
			StripThoughtSignature:            true,
			SanitizeAnthropicToolSchemas:     true,
			StripUnsignedThinkingBlocks:      true,
			StripForeignSignedThinkingBlocks: true,
			DowngradeForcedToolChoice:        true,
			StripOutputConfigFormat:          true,
			ClampEffortXhighTo:               "max",
			DeleteKeys:                       []string{"temperature", "top_p", "thinking"},
			DefaultMaxTokensKey:              "max_tokens",
			DefaultMaxTokensValue:            4096,
		},
		"openai-target": {
			Model:                   "gpt-4.1",
			DeleteKeys:              []string{"thinking", "reasoning_effort", "max_tokens"},
			SetMaxCompletionTokens:  int64Pointer(8192),
			ClampMaxCompTokensValue: 4096,
			InjectStreamUsage:       true,
		},
		"forced-effort": {
			Model:                   "claude-sonnet-4-5",
			RewriteThinkingAdaptive: true,
			OutputConfigEffort:      "high",
			ForceOutputConfigEffort: "high",
			FloorMaxTokensValue:     32000,
			ClampMaxTokensKey:       "max_tokens",
			ClampMaxTokensValue:     32000,
			StripThinkingBlocks:     true,
		},
	}

	for bodyName, body := range bodies {
		for overrideName, ov := range overrides {
			t.Run(bodyName+"/"+overrideName, func(t *testing.T) {
				want, wantErr := referenceApplyOverrides(body, ov)
				got, gotErr := applyOverrides(body, ov)
				require.NoError(t, gotErr)
				if wantErr != nil {
					require.Error(t, gotErr, "reference implementation failed: %v", wantErr)
					return
				}
				require.True(t, gjson.ValidBytes(got), "output must stay valid JSON: %s", got)
				assert.JSONEq(t, string(want), string(got))
			})
		}
	}
}

func TestScanRootMembersMatchesGJSONSpans(t *testing.T) {
	bodies := []string{
		`{"a":1,"b":[1,2,{"c":"}"}],"d":{"e":"\""}}`,
		"{\n  \"model\": \"m\" ,\n  \"messages\": [{\"role\": \"user\", \"content\": \"hi\"}]\n}",
		`{}`,
		`{"plain":1,"weird key":2,"nested":{"a":{"b":[{}]}},"trailing":true}`,
	}
	for _, body := range bodies {
		members, ok := scanRootMembers([]byte(body))
		require.True(t, ok, "body must scan: %s", body)

		var want []rootMember
		gjson.GetBytes([]byte(body), "@this").ForEach(func(key, value gjson.Result) bool {
			want = append(want, rootMember{
				key:        key.String(),
				keyStart:   key.Index,
				valueStart: value.Index,
				valueEnd:   value.Index + len(value.Raw),
			})
			return true
		})
		assert.Equal(t, want, members, "spans must match gjson for %s", body)
	}

	_, ok := scanRootMembers([]byte(`[1,2]`))
	assert.False(t, ok, "array roots are rejected")
	_, ok = scanRootMembers([]byte(`{"a":}`))
	assert.False(t, ok, "malformed members are rejected")
}

func TestApplyOverridesRejectsNonObjectBody(t *testing.T) {
	_, err := applyOverrides([]byte(`[1,2]`), EmitOverrides{Model: "m"})
	require.ErrorIs(t, err, ErrNotJSONObject)
}

func int64Pointer(v int64) *int64 { return &v }

func allocatedBytesPerOverrideRun(t *testing.T, body []byte, ov EmitOverrides, iterations int) float64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := 0; i < iterations; i++ {
		out, err := applyOverrides(body, ov)
		require.NoError(t, err)
		require.NotEmpty(t, out)
	}
	runtime.ReadMemStats(&after)
	return float64(after.TotalAlloc-before.TotalAlloc) / float64(iterations)
}

func syntheticOverrideBody(size int) []byte {
	filler := strings.Repeat("x", size)
	return []byte(`{"model":"claude-opus-4-7","max_tokens":1024,"temperature":0.5,"top_p":0.9,"thinking":{"type":"enabled"},"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"` + filler + `"}]}]}`)
}

func referenceApplyOverrides(body []byte, ov EmitOverrides) ([]byte, error) {
	out := body
	var err error
	if out, err = referenceMessageEdits(out, ov); err != nil {
		return nil, err
	}
	if out, err = referenceTokenEdits(out, ov); err != nil {
		return nil, err
	}
	if out, err = referenceEffortEdits(out, ov); err != nil {
		return nil, err
	}
	for _, key := range ov.DeleteKeys {
		if out, err = sjson.DeleteBytes(out, key); err != nil {
			return nil, fmt.Errorf("delete %s: %w", key, err)
		}
	}
	if ov.StripOutputConfigFormat {
		if out, err = referenceStripOutputConfigFormat(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func referenceMessageEdits(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.StripThinkingBlocks {
		if out, err = stripThinkingBlocksBytes(out); err != nil {
			return nil, fmt.Errorf("strip thinking blocks: %w", err)
		}
	} else {
		if ov.StripUnsignedThinkingBlocks {
			if out, err = stripUnsignedThinkingBlocksBytes(out); err != nil {
				return nil, fmt.Errorf("strip unsigned thinking blocks: %w", err)
			}
		}
		if ov.StripForeignSignedThinkingBlocks {
			if out, err = stripForeignSignedThinkingBlocksBytes(out); err != nil {
				return nil, fmt.Errorf("strip foreign-signed thinking blocks: %w", err)
			}
		}
	}
	if ov.StripThoughtSignature {
		if out, err = stripThoughtSignatureBytes(out); err != nil {
			return nil, fmt.Errorf("strip thought_signature: %w", err)
		}
	}
	if ov.SanitizeToolUseIDs {
		if out, err = sanitizeToolUseIDsBytes(out); err != nil {
			return nil, fmt.Errorf("sanitize tool_use ids: %w", err)
		}
	}
	if ov.SanitizeAnthropicToolSchemas {
		if out, err = referenceSanitizeAnthropicToolSchemas(out); err != nil {
			return nil, fmt.Errorf("sanitize anthropic tool schemas: %w", err)
		}
	}
	if ov.DowngradeForcedToolChoice {
		if out, err = referenceDowngradeForcedToolChoice(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func referenceTokenEdits(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.Model != "" {
		if out, err = sjson.SetBytes(out, "model", ov.Model); err != nil {
			return nil, fmt.Errorf("set model: %w", err)
		}
	}
	if ov.SetMaxCompletionTokens != nil {
		if out, err = sjson.SetBytes(out, "max_completion_tokens", *ov.SetMaxCompletionTokens); err != nil {
			return nil, fmt.Errorf("set max_completion_tokens: %w", err)
		}
	}
	if ov.FloorMaxTokensValue > 0 {
		if r := gjson.GetBytes(out, "max_tokens"); r.Type == gjson.Number && r.Int() < ov.FloorMaxTokensValue {
			if out, err = sjson.SetBytes(out, "max_tokens", ov.FloorMaxTokensValue); err != nil {
				return nil, fmt.Errorf("floor max_tokens: %w", err)
			}
		}
	}
	if ov.ClampMaxTokensKey != "" && ov.ClampMaxTokensValue > 0 {
		out = clampFieldBytes(out, ov.ClampMaxTokensKey, ov.ClampMaxTokensValue)
	}
	if ov.ClampMaxCompTokensValue > 0 {
		out = clampFieldBytes(out, "max_completion_tokens", ov.ClampMaxCompTokensValue)
	}
	if ov.DefaultMaxTokensKey != "" && ov.DefaultMaxTokensValue > 0 && !gjson.GetBytes(out, ov.DefaultMaxTokensKey).Exists() {
		if out, err = sjson.SetBytes(out, ov.DefaultMaxTokensKey, ov.DefaultMaxTokensValue); err != nil {
			return nil, fmt.Errorf("set default %s: %w", ov.DefaultMaxTokensKey, err)
		}
	}
	if ov.InjectStreamUsage && gjson.GetBytes(out, "stream").Bool() {
		if out, err = sjson.SetBytes(out, "stream_options.include_usage", true); err != nil {
			return nil, fmt.Errorf("set stream_options.include_usage: %w", err)
		}
	}
	return out, nil
}

func referenceEffortEdits(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.RewriteThinkingAdaptive {
		if out, err = sjson.SetBytes(out, "thinking", map[string]string{"type": "adaptive"}); err != nil {
			return nil, fmt.Errorf("rewrite thinking to adaptive: %w", err)
		}
		if ov.OutputConfigEffort != "" && !gjson.GetBytes(out, "output_config.effort").Exists() {
			if out, err = sjson.SetBytes(out, "output_config.effort", ov.OutputConfigEffort); err != nil {
				return nil, fmt.Errorf("set output_config.effort: %w", err)
			}
		}
	}
	if ov.ClampEffortXhighTo != "" {
		for _, key := range []string{"effort", "output_config.effort"} {
			if gjson.GetBytes(out, key).String() != effortXhigh {
				continue
			}
			if out, err = sjson.SetBytes(out, key, ov.ClampEffortXhighTo); err != nil {
				return nil, fmt.Errorf("clamp %s: %w", key, err)
			}
		}
	}
	if ov.ForceOutputConfigEffort != "" {
		if out, err = sjson.SetBytes(out, "output_config.effort", ov.ForceOutputConfigEffort); err != nil {
			return nil, fmt.Errorf("set output_config.effort (forced): %w", err)
		}
		if out, err = sjson.DeleteBytes(out, "effort"); err != nil {
			return nil, fmt.Errorf("delete effort (forced): %w", err)
		}
	}
	return out, nil
}

func referenceSanitizeAnthropicToolSchemas(body []byte) ([]byte, error) {
	raw, changed, err := sanitizeAnthropicToolSchemasRaw(jsonpath.GetBytes(body, "tools"))
	if err != nil || !changed {
		return body, err
	}
	return sjson.SetRawBytes(body, "tools", []byte(raw))
}

func referenceDowngradeForcedToolChoice(body []byte) ([]byte, error) {
	tc := gjson.GetBytes(body, "tool_choice")
	if !tc.IsObject() {
		return body, nil
	}
	switch tc.Get("type").String() {
	case "any", "tool":
	default:
		return body, nil
	}
	out, err := sjson.SetBytes(body, "tool_choice", map[string]string{"type": "auto"})
	if err != nil {
		return nil, fmt.Errorf("downgrade tool_choice: %w", err)
	}
	if dp := tc.Get("disable_parallel_tool_use"); dp.Exists() {
		if out, err = sjson.SetRawBytes(out, "tool_choice.disable_parallel_tool_use", []byte(dp.Raw)); err != nil {
			return nil, fmt.Errorf("downgrade tool_choice: %w", err)
		}
	}
	return out, nil
}

func referenceStripOutputConfigFormat(body []byte) ([]byte, error) {
	if !gjson.GetBytes(body, "output_config.format").Exists() {
		return body, nil
	}
	out, err := sjson.DeleteBytes(body, "output_config.format")
	if err != nil {
		return nil, fmt.Errorf("delete output_config.format: %w", err)
	}
	if len(gjson.GetBytes(out, "output_config").Map()) > 0 {
		return out, nil
	}
	if out, err = sjson.DeleteBytes(out, "output_config"); err != nil {
		return nil, fmt.Errorf("delete empty output_config: %w", err)
	}
	return out, nil
}

func TestApplyOverridesEditsOnlyTheFirstDuplicateKey(t *testing.T) {
	body := []byte(`{"model":"old","model":"second","max_tokens":100}`)

	got, err := applyOverrides(body, EmitOverrides{Model: "new"})
	require.NoError(t, err)
	require.True(t, gjson.ValidBytes(got), "output must stay valid JSON: %s", got)

	require.Equal(t, 1, strings.Count(string(got), `"new"`),
		"only the first occurrence may take the edit: %s", got)
	require.Contains(t, string(got), `"second"`,
		"later duplicates must be copied verbatim: %s", got)
	require.Contains(t, string(got), `"max_tokens"`,
		"untouched members must survive: %s", got)
}

func TestApplyOverridesDeletesOnlyTheFirstDuplicateKey(t *testing.T) {
	body := []byte(`{"thinking":{"a":1},"thinking":{"b":2},"model":"m"}`)

	got, err := applyOverrides(body, EmitOverrides{DeleteKeys: []string{"thinking"}})
	require.NoError(t, err)
	require.True(t, gjson.ValidBytes(got), "output must stay valid JSON: %s", got)

	require.Equal(t, 1, strings.Count(string(got), `"thinking"`),
		"only the first occurrence may be deleted: %s", got)
	require.Contains(t, string(got), `{"b":2}`,
		"the later duplicate must be copied verbatim: %s", got)
}
