package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const anthropicCachedBlocksBody = `{
	"model": "claude-opus-4-7",
	"max_tokens": 512,
	"system": [
		{"type": "text", "text": "x-anthropic-billing-header: cc_version=2.1.141; cc_entrypoint=cli;"},
		{"type": "text", "text": "Long cached system instructions.", "cache_control": {"type": "ephemeral"}},
		{"type": "text", "text": "Trailing uncached system note."}
	],
	"messages": [
		{
			"role": "user",
			"content": [
				{"type": "text", "text": "Cached single user block.", "cache_control": {"type": "ephemeral", "ttl": "1h"}}
			]
		},
		{
			"role": "assistant",
			"content": [
				{"type": "text", "text": "Cached assistant reply.", "cache_control": {"type": "ephemeral"}}
			]
		},
		{
			"role": "user",
			"content": [
				{"type": "text", "text": "First uncached part."},
				{"type": "text", "text": "Second cached part.", "cache_control": {"type": "ephemeral"}},
				{"type": "image", "source": {"type": "url", "url": "https://example.com/a.png"}, "cache_control": {"type": "ephemeral"}}
			]
		}
	]
}`

func TestPrepareOpenAI_AnthropicCacheControl_PreservedOnOpenRouter(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicCachedBlocksBody))
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4-pro",
		TargetProvider: providers.ProviderOpenRouter,
		Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
	})
	require.NoError(t, err)

	msgs := gjson.GetBytes(prep.Body, "messages").Array()
	require.Len(t, msgs, 4)

	sys := msgs[0]
	assert.Equal(t, "system", sys.Get("role").String())
	require.True(t, sys.Get("content").IsArray(), "OpenRouter system message must emit content-part array to preserve cache_control")
	sysParts := sys.Get("content").Array()
	require.Len(t, sysParts, 2)
	assert.Equal(t, "text", sysParts[0].Get("type").String())
	assert.Equal(t, "Long cached system instructions.", sysParts[0].Get("text").String())
	assert.Equal(t, "ephemeral", sysParts[0].Get("cache_control.type").String())
	assert.Equal(t, "Trailing uncached system note.", sysParts[1].Get("text").String())
	assert.False(t, sysParts[1].Get("cache_control").Exists())
	assert.NotContains(t, string(prep.Body), "x-anthropic-billing-header")

	user1 := msgs[1]
	assert.Equal(t, "user", user1.Get("role").String())
	require.True(t, user1.Get("content").IsArray(), "single cached user block must not collapse to plain string on OpenRouter")
	user1Parts := user1.Get("content").Array()
	require.Len(t, user1Parts, 1)
	assert.Equal(t, "Cached single user block.", user1Parts[0].Get("text").String())
	assert.Equal(t, "ephemeral", user1Parts[0].Get("cache_control.type").String())
	assert.Equal(t, "1h", user1Parts[0].Get("cache_control.ttl").String())

	assistant := msgs[2]
	assert.Equal(t, "assistant", assistant.Get("role").String())
	require.True(t, assistant.Get("content").IsArray(), "cached assistant block must not collapse to plain string on OpenRouter")
	asstParts := assistant.Get("content").Array()
	require.Len(t, asstParts, 1)
	assert.Equal(t, "Cached assistant reply.", asstParts[0].Get("text").String())
	assert.Equal(t, "ephemeral", asstParts[0].Get("cache_control.type").String())

	user2 := msgs[3]
	assert.Equal(t, "user", user2.Get("role").String())
	require.True(t, user2.Get("content").IsArray())
	user2Parts := user2.Get("content").Array()
	require.Len(t, user2Parts, 3)
	assert.Equal(t, "First uncached part.", user2Parts[0].Get("text").String())
	assert.False(t, user2Parts[0].Get("cache_control").Exists())
	assert.Equal(t, "Second cached part.", user2Parts[1].Get("text").String())
	assert.Equal(t, "ephemeral", user2Parts[1].Get("cache_control.type").String())
	assert.Equal(t, "image_url", user2Parts[2].Get("type").String())
	assert.Equal(t, "ephemeral", user2Parts[2].Get("cache_control.type").String())
}

func TestPrepareOpenAI_AnthropicCacheControl_SystemReminderAppendedUncachedOnOpenRouter(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-7",
		"max_tokens": 512,
		"system": [
			{"type": "text", "text": "Cached system prompt.", "cache_control": {"type": "ephemeral"}}
		],
		"tools": [{"name": "Edit", "description": "edit", "input_schema": {"type": "object"}}],
		"messages": [{"role": "user", "content": "hi"}]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4-pro",
		TargetProvider: providers.ProviderOpenRouter,
		Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
	})
	require.NoError(t, err)

	sys := gjson.GetBytes(prep.Body, "messages.0")
	require.Equal(t, "system", sys.Get("role").String())
	require.True(t, sys.Get("content").IsArray())
	parts := sys.Get("content").Array()
	require.Len(t, parts, 2)
	assert.Equal(t, "Cached system prompt.", parts[0].Get("text").String())
	assert.Equal(t, "ephemeral", parts[0].Get("cache_control.type").String())
	assert.Contains(t, parts[1].Get("text").String(), "byte-for-byte")
	assert.False(t, parts[1].Get("cache_control").Exists(), "appended reminder must not carry cache_control")
}

func TestPrepareOpenAI_AnthropicCacheControl_FlattenedForNonOpenRouter(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicCachedBlocksBody))
	require.NoError(t, err)

	for _, tc := range []struct {
		provider string
		model    string
	}{
		{provider: providers.ProviderFireworks, model: "deepseek/deepseek-v4-pro"},
		{provider: providers.ProviderDeepInfra, model: "deepseek/deepseek-v4-pro"},
		{provider: providers.ProviderOpenAI, model: "gpt-4o"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
				TargetModel:    tc.model,
				TargetProvider: tc.provider,
				Capabilities:   router.Lookup(tc.model),
			})
			require.NoError(t, err)

			assert.NotContains(t, string(prep.Body), "cache_control")
			msgs := gjson.GetBytes(prep.Body, "messages").Array()
			require.Len(t, msgs, 4)
			assert.Equal(t, gjson.String, msgs[0].Get("content").Type)
			assert.Equal(t, "Long cached system instructions.\nTrailing uncached system note.", msgs[0].Get("content").String())
			assert.Equal(t, gjson.String, msgs[1].Get("content").Type)
			assert.Equal(t, "Cached single user block.", msgs[1].Get("content").String())
			assert.Equal(t, gjson.String, msgs[2].Get("content").Type)
			assert.Equal(t, "Cached assistant reply.", msgs[2].Get("content").String())
		})
	}
}

func TestPrepareOpenAI_AnthropicNoCacheControl_StaysFlatOnOpenRouter(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-7",
		"max_tokens": 512,
		"system": [
			{"type": "text", "text": "Plain system block one."},
			{"type": "text", "text": "Plain system block two."}
		],
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Plain user block."}]},
			{"role": "assistant", "content": [{"type": "text", "text": "Plain assistant block."}]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4-pro",
		TargetProvider: providers.ProviderOpenRouter,
		Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
	})
	require.NoError(t, err)

	msgs := gjson.GetBytes(prep.Body, "messages").Array()
	require.Len(t, msgs, 3)
	assert.Equal(t, gjson.String, msgs[0].Get("content").Type)
	assert.Equal(t, "Plain system block one.\nPlain system block two.", msgs[0].Get("content").String())
	assert.Equal(t, gjson.String, msgs[1].Get("content").Type)
	assert.Equal(t, "Plain user block.", msgs[1].Get("content").String())
	assert.Equal(t, gjson.String, msgs[2].Get("content").Type)
	assert.Equal(t, "Plain assistant block.", msgs[2].Get("content").String())
}

func TestPrepareOpenAI_AnthropicCacheControl_SanitizesFirstPartyFieldsOnOpenRouter(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-7",
		"max_tokens": 512,
		"system": [
			{"type": "text", "text": "System prompt.", "cache_control": {"type": "ephemeral", "ttl": "1h", "scope": "global", "evict_on_complete": true}}
		],
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "User prompt.", "cache_control": {"type": "ephemeral", "scope": "org", "evict_on_complete": false, "unknown_field": 123}},
					{"type": "image", "source": {"type": "url", "url": "https://example.com/img.png"}, "cache_control": {"type": "ephemeral", "ttl": "5m", "scope": "global", "evict_on_complete": true}},
					{"type": "text", "text": "Invalid type block.", "cache_control": {"type": "persistent"}}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "text", "text": "Assistant reply.", "cache_control": {"type": "ephemeral", "ttl": "invalid", "scope": "global"}}
				]
			}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "deepseek/deepseek-v4-pro",
		TargetProvider: providers.ProviderOpenRouter,
		Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
	})
	require.NoError(t, err)

	assert.NotContains(t, string(prep.Body), `"scope"`)
	assert.NotContains(t, string(prep.Body), `"evict_on_complete"`)
	assert.NotContains(t, string(prep.Body), `"unknown_field"`)

	msgs := gjson.GetBytes(prep.Body, "messages").Array()
	require.Len(t, msgs, 3)

	sysCC := msgs[0].Get("content.0.cache_control")
	assert.Equal(t, `{"type":"ephemeral","ttl":"1h"}`, sysCC.Raw)

	userParts := msgs[1].Get("content").Array()
	require.Len(t, userParts, 3)
	assert.Equal(t, `{"type":"ephemeral"}`, userParts[0].Get("cache_control").Raw)
	assert.Equal(t, `{"type":"ephemeral","ttl":"5m"}`, userParts[1].Get("cache_control").Raw)
	assert.False(t, userParts[2].Get("cache_control").Exists())

	asstCC := msgs[2].Get("content.0.cache_control")
	assert.Equal(t, `{"type":"ephemeral"}`, asstCC.Raw)
}

func TestPrepareOpenAI_AnthropicCacheControl_ToolResultPreservedOnOpenRouter(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-7",
		"max_tokens": 512,
		"messages": [
			{
				"role": "assistant",
				"content": [
					{"type": "tool_use", "id": "toolu_1", "name": "read_file", "input": {"path": "a.go"}},
					{"type": "tool_use", "id": "toolu_2", "name": "read_file", "input": {"path": "b.go"}},
					{"type": "tool_use", "id": "toolu_3", "name": "read_file", "input": {"path": "c.go"}},
					{"type": "tool_use", "id": "toolu_4", "name": "read_file", "input": {"path": "empty.go"}}
				]
			},
			{
				"role": "user",
				"content": [
					{"type": "tool_result", "tool_use_id": "toolu_1", "content": "string tool output", "cache_control": {"type": "ephemeral", "scope": "global"}},
					{
						"type": "tool_result",
						"tool_use_id": "toolu_2",
						"content": [
							{"type": "text", "text": "part one"},
							{"type": "text", "text": "part two", "cache_control": {"type": "ephemeral", "ttl": "1h", "evict_on_complete": true}}
						]
					},
					{
						"type": "tool_result",
						"tool_use_id": "toolu_3",
						"content": [
							{"type": "text", "text": "chunk a"},
							{"type": "text", "text": "chunk b"}
						],
						"cache_control": {"type": "ephemeral"}
					},
					{"type": "tool_result", "tool_use_id": "toolu_4", "content": "", "cache_control": {"type": "ephemeral"}}
				]
			}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	t.Run("OpenRouter preserves sanitized cache_control on tool_result", func(t *testing.T) {
		prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "deepseek/deepseek-v4-pro",
			TargetProvider: providers.ProviderOpenRouter,
			Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
		})
		require.NoError(t, err)

		assert.NotContains(t, string(prep.Body), `"scope"`)
		assert.NotContains(t, string(prep.Body), `"evict_on_complete"`)

		msgs := gjson.GetBytes(prep.Body, "messages").Array()
		require.Len(t, msgs, 5)

		tool1 := msgs[1]
		assert.Equal(t, "tool", tool1.Get("role").String())
		require.True(t, tool1.Get("content").IsArray())
		require.Len(t, tool1.Get("content").Array(), 1)
		assert.Equal(t, "string tool output", tool1.Get("content.0.text").String())
		assert.Equal(t, `{"type":"ephemeral"}`, tool1.Get("content.0.cache_control").Raw)

		tool2 := msgs[2]
		assert.Equal(t, "tool", tool2.Get("role").String())
		require.True(t, tool2.Get("content").IsArray())
		parts2 := tool2.Get("content").Array()
		require.Len(t, parts2, 2)
		assert.Equal(t, "part one", parts2[0].Get("text").String())
		assert.False(t, parts2[0].Get("cache_control").Exists())
		assert.Equal(t, "part two", parts2[1].Get("text").String())
		assert.Equal(t, `{"type":"ephemeral","ttl":"1h"}`, parts2[1].Get("cache_control").Raw)

		tool3 := msgs[3]
		assert.Equal(t, "tool", tool3.Get("role").String())
		require.True(t, tool3.Get("content").IsArray())
		parts3 := tool3.Get("content").Array()
		require.Len(t, parts3, 2)
		assert.Equal(t, "chunk a", parts3[0].Get("text").String())
		assert.False(t, parts3[0].Get("cache_control").Exists())
		assert.Equal(t, "chunk b", parts3[1].Get("text").String())
		assert.Equal(t, `{"type":"ephemeral"}`, parts3[1].Get("cache_control").Raw)

		tool4 := msgs[4]
		assert.Equal(t, "tool", tool4.Get("role").String())
		assert.Equal(t, gjson.String, tool4.Get("content").Type)
		assert.Equal(t, "", tool4.Get("content").String())
	})

	t.Run("non-OpenRouter flattens tool_result to plain string", func(t *testing.T) {
		prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
			TargetModel:    "deepseek/deepseek-v4-pro",
			TargetProvider: providers.ProviderFireworks,
			Capabilities:   router.Lookup("deepseek/deepseek-v4-pro"),
		})
		require.NoError(t, err)

		assert.NotContains(t, string(prep.Body), "cache_control")
		msgs := gjson.GetBytes(prep.Body, "messages").Array()
		require.Len(t, msgs, 5)
		assert.Equal(t, gjson.String, msgs[1].Get("content").Type)
		assert.Equal(t, "string tool output", msgs[1].Get("content").String())
		assert.Equal(t, gjson.String, msgs[2].Get("content").Type)
		assert.Equal(t, "part one\npart two", msgs[2].Get("content").String())
	})
}
