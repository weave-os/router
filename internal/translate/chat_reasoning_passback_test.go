package translate_test

import (
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func claudeCodeChatToolLoop() []byte {
	return []byte(`{
		"model":"claude-sonnet-4-6","max_tokens":1024,"stream":true,
		"tools":[{"name":"Read","description":"read","input_schema":{"type":"object","properties":{}}}],
		"messages":[
			{"role":"user","content":"read main.go"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"Need to read main.go first.","signature":""},
				{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"main.go"}}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"}]}
		]
	}`)
}

func TestChatAssistantFromAnthropic_ReplaysCurrentTurnThinking(t *testing.T) {
	env, err := translate.ParseAnthropic(claudeCodeChatToolLoop())
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4.1-flash",
		TargetProvider: providers.ProviderFireworks,
		Capabilities:   router.Lookup("deepseek/deepseek-v4.1-flash"),
	})
	require.NoError(t, err)

	assistant := gjson.GetBytes(prep.Body, `messages.#(role=="assistant")`)
	require.True(t, assistant.Exists(), string(prep.Body))
	assert.Equal(t, "Need to read main.go first.", assistant.Get("reasoning_content").String())
	assert.Equal(t, "toolu_1", assistant.Get("tool_calls.0.id").String())
	assert.Equal(t, "read main.go", gjson.GetBytes(prep.Body, "messages.0.content").String())
}

func TestChatAssistantFromAnthropic_SkipsRedactedThinking(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-6","max_tokens":1024,
		"tools":[{"name":"Read","description":"read","input_schema":{"type":"object","properties":{}}}],
		"messages":[
			{"role":"user","content":"read main.go"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"Need to read main.go first.","signature":""},
				{"type":"redacted_thinking","data":"opaque-redacted-payload"},
				{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"}]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4.1-flash",
		TargetProvider: providers.ProviderFireworks,
		Capabilities:   router.Lookup("deepseek/deepseek-v4.1-flash"),
	})
	require.NoError(t, err)
	assistant := gjson.GetBytes(prep.Body, `messages.#(role=="assistant")`)
	require.True(t, assistant.Exists())
	assert.Equal(t, "Need to read main.go first.", assistant.Get("reasoning_content").String())
	assert.NotContains(t, string(prep.Body), "opaque-redacted-payload")
}

func TestChatAssistantFromAnthropic_DropsThinkingFromEarlierTurns(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-6","max_tokens":1024,
		"tools":[{"name":"Read","description":"read","input_schema":{"type":"object","properties":{}}}],
		"messages":[
			{"role":"user","content":"prompt A"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"reasoning for prompt A","signature":""},
				{"type":"text","text":"answer A"}
			]},
			{"role":"user","content":"prompt B"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"reasoning for prompt B","signature":""},
				{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"main.go"}}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"package main"}]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4.1-flash",
		TargetProvider: providers.ProviderFireworks,
		Capabilities:   router.Lookup("deepseek/deepseek-v4.1-flash"),
	})
	require.NoError(t, err)

	require.NotContains(t, string(prep.Body), "reasoning for prompt A")
	assistants := gjson.GetBytes(prep.Body, `messages.#(role=="assistant")#`)
	require.Len(t, assistants.Array(), 2, string(prep.Body))
	assert.False(t, assistants.Array()[0].Get("reasoning_content").Exists(), string(prep.Body))
	assert.Equal(t, "reasoning for prompt B", assistants.Array()[1].Get("reasoning_content").String())
}

func TestChatAssistantFromAnthropic_SkipsReasoningDisabledTargets(t *testing.T) {
	cases := []struct {
		name      string
		model     string
		provider  string
		hasReason bool
	}{
		{"deepseek on openrouter disables reasoning", "deepseek/deepseek-v4.1-flash", providers.ProviderOpenRouter, false},
		{"glm-5.1 disables reasoning", "z-ai/glm-5.1", providers.ProviderFireworks, false},
		{"deepseek on fireworks keeps reasoning", "deepseek/deepseek-v4.1-flash", providers.ProviderFireworks, true},
		{"glm-5.1 on openrouter disables reasoning", "z-ai/glm-5.1", providers.ProviderOpenRouter, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := translate.ParseAnthropic(claudeCodeChatToolLoop())
			require.NoError(t, err)
			prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
				TargetModel:    tc.model,
				TargetProvider: tc.provider,
				Capabilities:   router.Lookup(tc.model),
			})
			require.NoError(t, err)
			assistant := gjson.GetBytes(prep.Body, `messages.#(role=="assistant")`)
			require.True(t, assistant.Exists(), string(prep.Body))
			if tc.hasReason {
				assert.Equal(t, "Need to read main.go first.", assistant.Get("reasoning_content").String())
				return
			}
			assert.False(t, assistant.Get("reasoning_content").Exists(), string(prep.Body))
		})
	}
}

func prepareChatToolLoop(t *testing.T, body []byte, opts translate.EmitOptions) gjson.Result {
	t.Helper()
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	opts.Capabilities = router.Lookup(opts.TargetModel)
	prep, err := env.PrepareOpenAI(http.Header{}, opts)
	require.NoError(t, err)
	return gjson.ParseBytes(prep.Body)
}

// Only unsigned thinking came from a Chat upstream; signed thinking belongs to
// Anthropic or a Responses model and is not replayed as another model's own.
func TestChatAssistantFromAnthropic_SkipsSignedThinking(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-6","max_tokens":1024,
		"tools":[{"name":"Read","description":"read","input_schema":{"type":"object","properties":{}}}],
		"messages":[
			{"role":"user","content":"read main.go"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"signed claude reasoning","signature":"EqQBCkgIBxABGAIiQL"},
				{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"}]}
		]
	}`)
	doc := prepareChatToolLoop(t, body, translate.EmitOptions{TargetModel: "deepseek/deepseek-v4.1-flash", TargetProvider: providers.ProviderFireworks})
	assert.NotContains(t, doc.Raw, "signed claude reasoning")
}

func TestChatAssistantFromAnthropic_ReplaysEachAssistantInTheLoop(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-6","max_tokens":1024,
		"tools":[{"name":"Read","description":"read","input_schema":{"type":"object","properties":{}}}],
		"messages":[
			{"role":"user","content":"read both files"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"first ","signature":""},
				{"type":"thinking","thinking":"step","signature":""},
				{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"a.go"}}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"a"}]},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"second step","signature":""},
				{"type":"tool_use","id":"toolu_2","name":"Read","input":{"file_path":"b.go"}}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","content":"b"}]}
		]
	}`)
	doc := prepareChatToolLoop(t, body, translate.EmitOptions{TargetModel: "deepseek/deepseek-v4.1-flash", TargetProvider: providers.ProviderFireworks})
	assistants := doc.Get(`messages.#(role=="assistant")#`).Array()
	require.Len(t, assistants, 2, doc.Raw)
	assert.Equal(t, "first step", assistants[0].Get("reasoning_content").String())
	assert.Equal(t, "second step", assistants[1].Get("reasoning_content").String())
}

// Hosts with no reasoning_content field, turns the router sends with reasoning
// off, and models that reason in <think> tags get no replayed reasoning.
func TestChatAssistantFromAnthropic_SkipsTargetsWithoutChatReasoning(t *testing.T) {
	cases := []struct {
		name string
		opts translate.EmitOptions
	}{
		{"official OpenAI", translate.EmitOptions{TargetModel: "gpt-5.6-sol", TargetProvider: providers.ProviderOpenAI}},
		{"OpenAI gateway", translate.EmitOptions{TargetModel: "deepseek/deepseek-v4.1-flash", TargetProvider: providers.ProviderOpenAIGateway}},
		{"xAI", translate.EmitOptions{TargetModel: "deepseek/deepseek-v4.1-flash", TargetProvider: providers.ProviderXAI}},
		{"reasoning effort forced off", translate.EmitOptions{TargetModel: "deepseek/deepseek-v4.1-flash", TargetProvider: providers.ProviderFireworks, ForceReasoningEffort: "none"}},
		{"think-tag model", translate.EmitOptions{TargetModel: "xiaomi/mimo-v2.5-pro", TargetProvider: providers.ProviderFireworks}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := prepareChatToolLoop(t, claudeCodeChatToolLoop(), tc.opts)
			assistant := doc.Get(`messages.#(role=="assistant")`)
			require.True(t, assistant.Exists(), doc.Raw)
			assert.False(t, assistant.Get("reasoning_content").Exists(), doc.Raw)
		})
	}
}

// A request that turns thinking off gets no replayed reasoning either.
func TestChatAssistantFromAnthropic_SkipsWhenThinkingDisabled(t *testing.T) {
	body := []byte(strings.Replace(string(claudeCodeChatToolLoop()), `"stream":true,`, `"stream":true,"thinking":{"type":"disabled"},`, 1))
	doc := prepareChatToolLoop(t, body, translate.EmitOptions{TargetModel: "deepseek/deepseek-v4.1-flash", TargetProvider: providers.ProviderFireworks})
	assistant := doc.Get(`messages.#(role=="assistant")`)
	require.True(t, assistant.Exists(), doc.Raw)
	assert.False(t, assistant.Get("reasoning_content").Exists(), doc.Raw)
}
