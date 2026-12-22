package translate_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepareChatOnResponses emits a chat/completions request onto the Responses
// wire format and returns the decoded body.
func prepareChatOnResponses(t *testing.T, body string, opts translate.EmitOptions) map[string]any {
	t.Helper()
	env, err := translate.ParseOpenAI([]byte(body))
	require.NoError(t, err)
	prep, err := env.PrepareOpenAIResponses(http.Header{}, opts)
	require.NoError(t, err)
	require.Equal(t, providers.EndpointResponses, prep.Endpoint)
	var out map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &out))
	return out
}

func chatOnResponsesOpts() translate.EmitOptions {
	return translate.EmitOptions{TargetModel: "gpt-5.6-luna", Capabilities: router.Lookup("gpt-5.6-luna")}
}

// A tool turn from a chat client: the history becomes typed Responses input
// items, tool calls become function_call items, tool results become
// function_call_output items, and tools take the flat function shape.
func TestPrepareOpenAIResponses_FromChatCompletions_RequestShape(t *testing.T) {
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna","max_tokens":2048,
      "messages":[
        {"role":"system","content":"You are helpful."},
        {"role":"developer","content":"Be terse."},
        {"role":"user","content":"fix the bug"},
        {"role":"assistant","content":"I'll look","tool_calls":[
          {"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"ls\"}"}}
        ]},
        {"role":"tool","tool_call_id":"call_1","content":"file.go"}
      ],
      "tools":[{"type":"function","function":{"name":"bash","description":"run","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}}],
      "tool_choice":"auto",
      "parallel_tool_calls":false,
      "reasoning_effort":"high"
    }`, chatOnResponsesOpts())

	assert.Equal(t, "gpt-5.6-luna", out["model"])
	assert.Equal(t, true, out["stream"], "the upstream always streams; a non-streaming client is served from the buffered translation")
	assert.Equal(t, false, out["store"])
	assert.Equal(t, "You are helpful.\nBe terse.", out["instructions"],
		"the leading system/developer run is hoisted into instructions")
	reasoning, _ := out["reasoning"].(map[string]any)
	require.NotNil(t, reasoning)
	assert.Equal(t, "high", reasoning["effort"])
	assert.Equal(t, "detailed", reasoning["summary"],
		"summaries are the only reasoning a chat client can render")
	assert.Equal(t, false, out["parallel_tool_calls"])
	assert.Equal(t, "auto", out["tool_choice"])

	input, _ := out["input"].([]any)
	require.Len(t, input, 4, "hoisted system+developer leave user, assistant text, function_call, function_call_output")

	user, _ := input[0].(map[string]any)
	assert.Equal(t, "user", user["role"])
	userParts, _ := user["content"].([]any)
	require.Len(t, userParts, 1)
	part, _ := userParts[0].(map[string]any)
	assert.Equal(t, "input_text", part["type"])
	assert.Equal(t, "fix the bug", part["text"])

	assistant, _ := input[1].(map[string]any)
	assistantParts, _ := assistant["content"].([]any)
	require.Len(t, assistantParts, 1)
	aPart, _ := assistantParts[0].(map[string]any)
	assert.Equal(t, "output_text", aPart["type"], "assistant text takes output_text on the Responses wire")

	call, _ := input[2].(map[string]any)
	assert.Equal(t, "function_call", call["type"])
	assert.Equal(t, "call_1", call["call_id"])
	assert.Equal(t, "bash", call["name"])
	assert.Equal(t, `{"command":"ls"}`, call["arguments"], "arguments stay a JSON-encoded string")

	result, _ := input[3].(map[string]any)
	assert.Equal(t, "function_call_output", result["type"])
	assert.Equal(t, "call_1", result["call_id"], "the output must key off the same call_id or the turn 400s")
	assert.Equal(t, "file.go", result["output"])

	tools, _ := out["tools"].([]any)
	require.Len(t, tools, 1)
	tool, _ := tools[0].(map[string]any)
	assert.Equal(t, "function", tool["type"])
	assert.Equal(t, "bash", tool["name"], "Responses tools are flat — no nested function wrapper")
	assert.NotNil(t, tool["parameters"])
}

func TestPrepareOpenAIResponses_FromChatCompletions_ClosesNestedWorkflowArgsSchemas(t *testing.T) {
	out := prepareChatOnResponses(t, `{
	  "model":"copilot",
	  "messages":[{"role":"user","content":"run workflow"}],
	  "tools":[{"type":"function","function":{"name":"run_dynamic_workflow","parameters":{
	    "type":"object",
	    "properties":{"args":{"type":"object","properties":{"workflow":{"type":"string","oneOf":[{"type":"string"},{"type":"null"}]}},"required":["workflow"]}},
	    "required":["args"]
	  }}}]
	}`, translate.EmitOptions{TargetModel: "gpt-6-luna", Capabilities: router.Lookup("gpt-6-luna")})

	tools, _ := out["tools"].([]any)
	require.Len(t, tools, 1)
	tool, _ := tools[0].(map[string]any)
	params, _ := tool["parameters"].(map[string]any)
	require.NotNil(t, params)
	assert.Equal(t, false, params["additionalProperties"])
	args := mustAs[map[string]any](t, mustAs[map[string]any](t, params["properties"])["args"])
	assert.Equal(t, false, args["additionalProperties"], "nested args objects must be closed for OpenAI")
	assert.Equal(t, false, tool["strict"], "object unions stay non-strict when strictification cannot preserve their semantics")
}

// A mid-conversation system message must stay in place: hoisting it to the
// front would shift the cacheable prefix on every turn.
func TestPrepareOpenAIResponses_FromChatCompletions_MidConversationSystemStaysInPlace(t *testing.T) {
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna",
      "messages":[
        {"role":"system","content":"lead"},
        {"role":"user","content":"one"},
        {"role":"system","content":"reminder"},
        {"role":"user","content":"two"}
      ]
    }`, chatOnResponsesOpts())

	assert.Equal(t, "lead", out["instructions"])
	input, _ := out["input"].([]any)
	require.Len(t, input, 3)
	mid, _ := input[1].(map[string]any)
	assert.Equal(t, "system", mid["role"], "the per-turn reminder keeps its position in the history")
}

// Multimodal parts a chat client sends must survive as typed Responses parts
// rather than being dropped on the floor.
func TestPrepareOpenAIResponses_FromChatCompletions_MultimodalParts(t *testing.T) {
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna",
      "messages":[{"role":"user","content":[
        {"type":"text","text":"what is this"},
        {"type":"image_url","image_url":{"url":"data:image/png;base64,AAA","detail":"high"}},
        {"type":"file","file":{"file_id":"file-123"}}
      ]}]
    }`, chatOnResponsesOpts())

	input, _ := out["input"].([]any)
	require.Len(t, input, 1)
	msg, _ := input[0].(map[string]any)
	parts, _ := msg["content"].([]any)
	require.Len(t, parts, 3)
	types := make([]string, 0, 3)
	for _, p := range parts {
		pm, _ := p.(map[string]any)
		types = append(types, mustAs[string](t, pm["type"]))
	}
	assert.Equal(t, []string{"input_text", "input_image", "input_file"}, types)
	img, _ := parts[1].(map[string]any)
	assert.Equal(t, "data:image/png;base64,AAA", img["image_url"])
	assert.Equal(t, "high", img["detail"])
	file, _ := parts[2].(map[string]any)
	assert.Equal(t, "file-123", file["file_id"])
}

// Structured outputs must reach the Responses `text.format` object; dropping
// them would hand the client free-form prose it can't parse.
func TestPrepareOpenAIResponses_FromChatCompletions_ResponseFormat(t *testing.T) {
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna",
      "messages":[{"role":"user","content":"hi"}],
      "response_format":{"type":"json_schema","json_schema":{"name":"answer","strict":true,"schema":{"type":"object","properties":{"a":{"type":"string"}}}}}
    }`, chatOnResponsesOpts())

	text, _ := out["text"].(map[string]any)
	require.NotNil(t, text)
	format, _ := text["format"].(map[string]any)
	require.NotNil(t, format)
	assert.Equal(t, "json_schema", format["type"])
	assert.Equal(t, "answer", format["name"])
	assert.Equal(t, true, format["strict"])
	assert.NotNil(t, format["schema"])
}

func TestPrepareOpenAIResponses_FromChatCompletions_NamedToolChoice(t *testing.T) {
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna",
      "messages":[{"role":"user","content":"hi"}],
      "tools":[{"type":"function","function":{"name":"bash","parameters":{"type":"object"}}}],
      "tool_choice":{"type":"function","function":{"name":"bash"}}
    }`, chatOnResponsesOpts())

	choice, _ := out["tool_choice"].(map[string]any)
	require.NotNil(t, choice)
	assert.Equal(t, "function", choice["type"])
	assert.Equal(t, "bash", choice["name"])
}

func TestPrepareOpenAIResponses_FromChatCompletions_AllowedToolsChoice(t *testing.T) {
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna",
      "messages":[{"role":"user","content":"hi"}],
      "tools":[
        {"type":"function","function":{"name":"bash","parameters":{"type":"object"}}},
        {"type":"function","function":{"name":"search","parameters":{"type":"object"}}}
      ],
      "tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"bash"}},{"type":"function","function":{"name":"search"}}]}}
    }`, chatOnResponsesOpts())

	choice, _ := out["tool_choice"].(map[string]any)
	require.NotNil(t, choice)
	assert.Equal(t, "allowed_tools", choice["type"])
	assert.Equal(t, "required", choice["mode"])
	tools, _ := choice["tools"].([]any)
	require.Len(t, tools, 2)
	assert.Equal(t, "bash", mustAs[map[string]any](t, tools[0])["name"])
	assert.Equal(t, "search", mustAs[map[string]any](t, tools[1])["name"])
}

func TestPrepareOpenAIResponses_FromChatCompletions_AllowedToolsBeyondEmittedCapDropped(t *testing.T) {
	var tools strings.Builder
	for i := range 129 {
		if i > 0 {
			tools.WriteByte(',')
		}
		fmt.Fprintf(&tools, `{"type":"function","function":{"name":"tool%d","parameters":{"type":"object"}}}`, i)
	}
	out := prepareChatOnResponses(t, `{
      "model":"gpt-5.6-luna",
      "messages":[{"role":"user","content":"hi"}],
      "tools":[`+tools.String()+`],
      "tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"tool128"}},{"type":"function","function":{"name":"tool0"}}]}}
    }`, chatOnResponsesOpts())

	declared, _ := out["tools"].([]any)
	require.Len(t, declared, 128)
	choice, _ := out["tool_choice"].(map[string]any)
	require.NotNil(t, choice)
	allowed, _ := choice["tools"].([]any)
	require.Len(t, allowed, 1, "tool128 is past the 128 emitted declarations and must not be referenced")
	assert.Equal(t, "tool0", mustAs[map[string]any](t, allowed[0])["name"])
}

func TestPrepareOpenAI_FromChatCompletions_AllowedToolsChoicePreserved(t *testing.T) {
	env, err := translate.ParseOpenAI([]byte(`{
      "model":"gpt-5.6-luna",
      "messages":[{"role":"user","content":"hi"}],
      "tools":[{"type":"function","function":{"name":"bash","parameters":{"type":"object"}}}],
      "tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"bash"}}]}}
    }`))
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetProvider: providers.ProviderOpenAI, TargetModel: "gpt-5.6-luna", Capabilities: router.Lookup("gpt-5.6-luna")})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &got))
	choice, ok := got["tool_choice"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "allowed_tools", choice["type"])
	allowed, ok := choice["allowed_tools"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "auto", allowed["mode"])
	tools, ok := allowed["tools"].([]any)
	require.True(t, ok)
	require.Len(t, tools, 1)
	tool, ok := tools[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "function", tool["type"])
	fn, ok := tool["function"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "bash", fn["name"])
}

// Requests using a chat-only knob must report as such so the proxy keeps them
// on chat/completions instead of silently dropping the field.
func TestRequiresChatCompletionsParams_OpenAIChatOnlyKnobs(t *testing.T) {
	caps := router.Lookup("gpt-5.6-luna")
	for _, tc := range []struct {
		name  string
		extra string
		want  bool
	}{
		{name: "plain turn is expressible", extra: ``},
		{name: "n>1", extra: `,"n":2`, want: true},
		{name: "frequency_penalty", extra: `,"frequency_penalty":0.5`, want: true},
		{name: "presence_penalty", extra: `,"presence_penalty":0.5`, want: true},
		{name: "logprobs", extra: `,"logprobs":true`, want: true},
		{name: "logit_bias", extra: `,"logit_bias":{"123":-100}`, want: true},
		{name: "seed", extra: `,"seed":7`, want: true},
		{name: "n=1 is the default and expressible", extra: `,"n":1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := translate.ParseOpenAI([]byte(`{"model":"gpt-5.6-luna","messages":[{"role":"user","content":"hi"}]` + tc.extra + `}`))
			require.NoError(t, err)
			assert.Equal(t, tc.want, env.RequiresChatCompletionsParams(caps))
		})
	}
}

// Inline audio has no Responses input part, so such a turn must stay on
// chat/completions rather than lose the audio.
func TestRequiresChatCompletionsParams_OpenAIInlineAudio(t *testing.T) {
	env, err := translate.ParseOpenAI([]byte(`{"model":"gpt-5.6-luna","messages":[{"role":"user","content":[
      {"type":"input_audio","input_audio":{"data":"AAA","format":"wav"}}
    ]}]}`))
	require.NoError(t, err)
	assert.True(t, env.RequiresChatCompletionsParams(router.Lookup("gpt-5.6-luna")))
}

// The compiled validator must cover chat function tools too, or a chat-ingress
// turn would silently skip schema validation an Anthropic one gets.
func TestToolValidator_CompilesOpenAIChatTools(t *testing.T) {
	env, err := translate.ParseOpenAI([]byte(`{"model":"gpt-5.6-luna","messages":[{"role":"user","content":"hi"}],
      "tools":[{"type":"function","function":{"name":"bash","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}}]}`))
	require.NoError(t, err)
	v := env.ToolValidator()
	require.NotNil(t, v)
	assert.True(t, v.KnownTool("bash"))
	assert.False(t, v.KnownTool("nope"))
}
