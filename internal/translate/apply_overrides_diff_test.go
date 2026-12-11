package translate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func int64Ptr(v int64) *int64 { return &v }

var diffOverrideCases = []struct {
	name string
	ov   EmitOverrides
}{
	{"empty", EmitOverrides{}},
	{"model", EmitOverrides{Model: "claude-sonnet-4-5"}},
	{"strip-thinking", EmitOverrides{StripThinkingBlocks: true}},
	{"strip-unsigned-foreign", EmitOverrides{StripUnsignedThinkingBlocks: true, StripForeignSignedThinkingBlocks: true}},
	{"strip-sig", EmitOverrides{StripThoughtSignature: true}},
	{"sanitize-ids", EmitOverrides{SanitizeToolUseIDs: true}},
	{"sanitize-schemas", EmitOverrides{SanitizeAnthropicToolSchemas: true}},
	{"all-block-rewrites", EmitOverrides{StripUnsignedThinkingBlocks: true, StripForeignSignedThinkingBlocks: true, StripThoughtSignature: true, SanitizeToolUseIDs: true}},
	{"strip-thinking-and-sig", EmitOverrides{StripThinkingBlocks: true, StripThoughtSignature: true, SanitizeToolUseIDs: true}},
	{"max-comp", EmitOverrides{SetMaxCompletionTokens: int64Ptr(4096)}},
	{"floor-max-tokens", EmitOverrides{FloorMaxTokensValue: 2048}},
	{"clamp-max-tokens", EmitOverrides{ClampMaxTokensKey: "max_tokens", ClampMaxTokensValue: 8192}},
	{"clamp-max-comp", EmitOverrides{ClampMaxCompTokensValue: 16384}},
	{"default-max-tokens", EmitOverrides{DefaultMaxTokensKey: "max_completion_tokens", DefaultMaxTokensValue: 1024}},
	{"default-present", EmitOverrides{DefaultMaxTokensKey: "max_tokens", DefaultMaxTokensValue: 1024}},
	{"inject-stream", EmitOverrides{InjectStreamUsage: true}},
	{"rewrite-adaptive", EmitOverrides{RewriteThinkingAdaptive: true, OutputConfigEffort: "medium"}},
	{"rewrite-adaptive-no-effort", EmitOverrides{RewriteThinkingAdaptive: true}},
	{"clamp-xhigh", EmitOverrides{ClampEffortXhighTo: effortMax}},
	{"force-effort", EmitOverrides{ForceOutputConfigEffort: "high"}},
	{"downgrade-tool-choice", EmitOverrides{DowngradeForcedToolChoice: true}},
	{"delete-keys", EmitOverrides{DeleteKeys: []string{"thinking", "effort", "output_config", "reasoning_effort"}}},
	{"delete-leading-and-append", EmitOverrides{Model: "claude-opus-4-5", SetMaxCompletionTokens: int64Ptr(4096), DeleteKeys: []string{"thinking", "effort"}}},
	{"delete-all-append", EmitOverrides{Model: "claude-opus-4-5", DeleteKeys: []string{"thinking", "effort", "output_config", "reasoning_effort"}}},
	{"delete-tools-keep-sanitize", EmitOverrides{SanitizeAnthropicToolSchemas: true, DeleteKeys: []string{"tools"}}},
	{"delete-tools-and-messages", EmitOverrides{SanitizeAnthropicToolSchemas: true, StripUnsignedThinkingBlocks: true, DeleteKeys: []string{"tools", "messages"}}},
	{"delete-messages-keep-strip", EmitOverrides{StripThinkingBlocks: true, DeleteKeys: []string{"messages"}}},
	{"strip-oc-format", EmitOverrides{StripOutputConfigFormat: true}},
	{"kitchen-sink", EmitOverrides{
		Model:                            "claude-opus-4-5",
		StripUnsignedThinkingBlocks:      true,
		StripForeignSignedThinkingBlocks: true,
		StripThoughtSignature:            true,
		SanitizeToolUseIDs:               true,
		SanitizeAnthropicToolSchemas:     true,
		SetMaxCompletionTokens:           int64Ptr(32000),
		ClampMaxCompTokensValue:          64000,
		DefaultMaxTokensKey:              "max_tokens",
		DefaultMaxTokensValue:            4096,
		InjectStreamUsage:                true,
		RewriteThinkingAdaptive:          true,
		OutputConfigEffort:               "low",
		ClampEffortXhighTo:               effortMax,
		DowngradeForcedToolChoice:        true,
		DeleteKeys:                       []string{"temperature", "top_p"},
		StripOutputConfigFormat:          true,
	}},
}

var diffBodies = map[string]string{
	"compact": `{"model":"claude-sonnet-4-5","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"hi"}]}`,
	"pretty":  "{\n  \"model\": \"m\",\n  \"max_tokens\": 1024,\n  \"stream\": true,\n  \"messages\": []\n}",
	"spaced":  `{ "model" : "m" , "stream" : true , "messages" : [] }`,
	"with-thinking": `{"model":"m","messages":[{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"","signature":"SIGNED"},` +
		`{"type":"thinking","thinking":"t","signature":""},` +
		`{"type":"redacted_thinking","data":"x"},` +
		`{"type":"tool_use","id":"call_a__thought__AA","name":"Read","input":{}},` +
		`{"type":"tool_result","tool_use_id":"call_b__thought__BB","content":"ok"},` +
		`{"type":"text","text":"done","thought_signature":"sig"}]}]}`,
	"tool-choice-any":           `{"model":"m","tool_choice":{"type":"any","disable_parallel_tool_use":true},"messages":[]}`,
	"tool-choice-tool":          `{"model":"m","tool_choice":{"type":"tool","name":"Read"},"messages":[]}`,
	"tool-choice-auto":          `{"model":"m","tool_choice":{"type":"auto"},"messages":[]}`,
	"output-config":             `{"model":"m","output_config":{"format":{"type":"json_schema"},"effort":"xhigh"},"messages":[]}`,
	"output-config-format-only": `{"model":"m","output_config":{"format":{"type":"json_schema"}},"messages":[]}`,
	"effort-toplevel":           `{"model":"m","effort":"xhigh","messages":[]}`,
	"stream-options":            `{"model":"m","stream":true,"stream_options":{"x":1},"messages":[]}`,
	"stream-options-absent":     `{"model":"m","stream":true,"messages":[]}`,
	"thinking-disabled":         `{"model":"m","thinking":{"type":"disabled"},"messages":[]}`,
	"max-tokens-only":           `{"model":"m","max_tokens":100,"messages":[]}`,
	"max-comp-only":             `{"model":"m","max_completion_tokens":100,"messages":[]}`,
	"both-max":                  `{"model":"m","max_tokens":100,"max_completion_tokens":200,"messages":[]}`,
	"tools":                     `{"model":"m","tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[]}`,
	"empty-object":              `{}`,
	"system-only":               `{"model":"m","system":[{"type":"text","text":"s"}],"messages":[]}`,
	"non-object-messages":       `{"model":"m","messages":"not-an-array"}`,
	"nested-whitespace":         "{\n  \"model\" : \"m\" ,\n  \"messages\" : []\n}",

	"leading-deletable":        `{"thinking":{"type":"enabled"},"effort":"high","model":"m","messages":[]}`,
	"leading-deletable-spaced": `{ "thinking" : {} , "effort" : "high" , "model" : "m" , "messages" : [] }`,
	"all-deletable":            `{"thinking":{},"effort":"high","output_config":{},"reasoning_effort":"low"}`,
	"all-deletable-keep-model": `{"thinking":{},"effort":"high","model":"m"}`,
	"leading-deletable-pretty": "{\n  \"thinking\": {\"type\": \"enabled\"},\n  \"effort\": \"high\",\n  \"model\": \"m\"\n}",
	"tools-and-messages":       `{"model":"m","tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"}]}`,
	"thinking-tools-messages":  `{"model":"m","tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"tool_use","id":"call_a__thought__AA","name":"Read","input":{}}]}]}`,
}

func TestApplyOverridesMatchesReference(t *testing.T) {
	for bodyName, body := range diffBodies {
		for _, tc := range diffOverrideCases {
			t.Run(bodyName+"/"+tc.name, func(t *testing.T) {
				got, gotErr := applyOverrides([]byte(body), tc.ov)
				want, wantErr := refApplyOverrides([]byte(body), tc.ov)
				if (gotErr == nil) != (wantErr == nil) {
					t.Fatalf("error mismatch: got %v, want %v", gotErr, wantErr)
				}
				if gotErr != nil {
					return
				}
				if string(got) != string(want) {
					t.Fatalf("byte mismatch for %s / %s\n got: %s\nwant: %s", bodyName, tc.name, got, want)
				}
			})
		}
	}
}

func FuzzApplyOverridesMatchesReference(f *testing.F) {
	for _, body := range diffBodies {
		f.Add(body)
	}
	f.Fuzz(func(t *testing.T, body string) {
		if !gjson.ValidBytes([]byte(body)) || !gjson.ParseBytes([]byte(body)).IsObject() {
			t.Skip()
		}
		for _, tc := range diffOverrideCases {
			got, gotErr := applyOverrides([]byte(body), tc.ov)
			want, wantErr := refApplyOverrides([]byte(body), tc.ov)
			if (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("error mismatch for %s on %q: got %v, want %v", tc.name, body, gotErr, wantErr)
			}
			if gotErr == nil && string(got) != string(want) {
				t.Fatalf("byte mismatch for %s on %q\n got: %s\nwant: %s", tc.name, body, got, want)
			}
		}
	})
}

func TestApplyOverridesRelocatesSystemMessageBetweenUnsignedAndForeignDrops(t *testing.T) {
	foreign := encodeOpenAIReasoningSignature("rs_1", "enc", "scope")
	body := `{"model":"m","messages":[` +
		`{"role":"user","content":[{"type":"text","text":"hi"}]},` +
		`{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""}]},` +
		`{"role":"assistant","content":[{"type":"server_tool_result","tool_use_id":"srv_1","content":"ok"},{"type":"thinking","thinking":"t","signature":"` + foreign + `"}]},` +
		`{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":"` + foreign + `"}]},` +
		`{"role":"system","content":[{"type":"tool_addition","tool":{"type":"tool_reference","name":"Read"}}]}` +
		`]}`
	ov := EmitOverrides{StripUnsignedThinkingBlocks: true, StripForeignSignedThinkingBlocks: true}

	got, gotErr := applyOverrides([]byte(body), ov)
	require.NoError(t, gotErr)
	want, wantErr := refApplyOverrides([]byte(body), ov)
	require.NoError(t, wantErr)
	assert.Equal(t, string(want), string(got))
}

func TestApplyOverridesNestedParentParity(t *testing.T) {
	bodies := map[string]string{
		"stream-options-string": `{"model":"m","stream":true,"stream_options":"legacy","messages":[]}`,
		"stream-options-number": `{"model":"m","stream":true,"stream_options":123,"messages":[]}`,
		"stream-options-bool":   `{"model":"m","stream":true,"stream_options":true,"messages":[]}`,
		"stream-options-array":  `{"model":"m","stream":true,"stream_options":[],"messages":[]}`,
		"output-config-string":  `{"model":"m","output_config":"bad","messages":[]}`,
		"output-config-null":    `{"model":"m","output_config":null,"messages":[]}`,
		"output-config-array":   `{"model":"m","output_config":[],"messages":[]}`,
	}
	overrides := map[string]EmitOverrides{
		"inject-stream-usage": {InjectStreamUsage: true},
		"force-output-effort": {ForceOutputConfigEffort: "high"},
		"rewrite-adaptive":    {RewriteThinkingAdaptive: true},
	}
	for bodyName, body := range bodies {
		for ovName, ov := range overrides {
			t.Run(bodyName+"/"+ovName, func(t *testing.T) {
				got, gotErr := applyOverrides([]byte(body), ov)
				want, wantErr := refApplyOverrides([]byte(body), ov)
				if (gotErr == nil) != (wantErr == nil) {
					t.Fatalf("error presence mismatch: got %v, want %v", gotErr, wantErr)
				}
				if gotErr != nil {
					return
				}
				assert.Equal(t, string(want), string(got))
			})
		}
	}
}
