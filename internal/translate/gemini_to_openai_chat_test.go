package translate

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const geminiAgentTurnBody = `{"model":"gemini-3.1-pro-preview","stream":true,
"systemInstruction":{"parts":[{"text":"You are an agent."}]},
"contents":[
 {"role":"user","parts":[{"text":"read main.go"}]},
 {"role":"model","parts":[{"text":"plan","thought":true},{"functionCall":{"name":"read_file","args":{"path":"main.go"}},"thoughtSignature":"sig"}]},
 {"role":"user","parts":[{"functionResponse":{"name":"read_file","response":{"content":"package main"}}}]}],
"tools":[{"functionDeclarations":[{"name":"read_file","description":"Read a file","parameters":{"type":"OBJECT","properties":{"path":{"type":"STRING"}},"required":["path"]}}]}],
"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}},
"generationConfig":{"maxOutputTokens":65535,"thinkingConfig":{"includeThoughts":true,"thinkingBudget":1024}}}`

func TestGeminiToOpenAIChatRejectsCachedContext(t *testing.T) {
	for _, tc := range []struct {
		name, cache string
	}{
		{"camelCase", `"cachedContent":"cachedContents/test-context"`},
		{"snake_case", `"cached_content":"cachedContents/test-context"`},
		{"malformed object", `"cachedContent":{"name":"cachedContents/test-context"}`},
		{"malformed boolean", `"cached_content":false`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(`{` + tc.cache + `,"contents":[{"role":"user","parts":[{"text":"summarize the cached document"}]}]}`)
			_, err := geminiToOpenAIChatBody(input)
			require.ErrorIs(t, err, ErrGeminiCachedContentRequiresNative)
		})
	}
}

func TestGeminiToOpenAIChatBodyMapsAgentTurn(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(geminiAgentTurnBody))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)

	assert.Equal(t, "gemini-3.1-pro-preview", got.Get("model").String())
	assert.True(t, got.Get("stream_options.include_usage").Bool())
	assert.Equal(t, "system", got.Get("messages.0.role").String())
	assert.Equal(t, "You are an agent.", got.Get("messages.0.content").String())
	assert.Equal(t, "read main.go", got.Get("messages.1.content.0.text").String())
	assert.Empty(t, got.Get("messages.2.content").String())
	assert.Equal(t, "call_gemini_0", got.Get("messages.2.tool_calls.0.id").String())
	assert.Equal(t, `{"path":"main.go"}`, got.Get("messages.2.tool_calls.0.function.arguments").String())
	assert.Equal(t, "tool", got.Get("messages.3.role").String())
	assert.Equal(t, "call_gemini_0", got.Get("messages.3.tool_call_id").String())
	assert.Equal(t, `{"content":"package main"}`, got.Get("messages.3.content").String())
	assert.Equal(t, "object", got.Get("tools.0.function.parameters.type").String())
	assert.Equal(t, "string", got.Get("tools.0.function.parameters.properties.path.type").String())
	assert.Equal(t, "auto", got.Get("tool_choice").String())
	assert.Equal(t, int64(65535), got.Get("max_tokens").Int())
	assert.Equal(t, "low", got.Get("reasoning_effort").String())
}

func TestGeminiToOpenAIChatBodyKeepsExplicitCallIDs(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[
 {"role":"model","parts":[{"functionCall":{"id":"a","name":"run","args":{}}},{"functionCall":{"id":"b","name":"run","args":{}}}]},
 {"role":"user","parts":[{"functionResponse":{"id":"b","name":"run","response":{}}},{"functionResponse":{"name":"run","response":{}}}]}]}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)
	assert.Equal(t, "b", got.Get("messages.1.tool_call_id").String())
	assert.Equal(t, "a", got.Get("messages.2.tool_call_id").String())
}

func TestPrepareAnthropicFromGeminiSource(t *testing.T) {
	env, err := ParseGemini([]byte(geminiAgentTurnBody))
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, EmitOptions{TargetModel: "claude-sonnet-4-6"})
	require.NoError(t, err)
	got := gjson.ParseBytes(prep.Body)
	assert.Equal(t, "claude-sonnet-4-6", got.Get("model").String())
	assert.Equal(t, "tool_use", got.Get(`messages.1.content.#(type=="tool_use").type`).String())
	assert.Equal(t, "tool_result", got.Get("messages.2.content.0.type").String())
}

func TestOpenAIChatToGeminiWriterStreamsTextAndToolCall(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "text/event-stream")
	w := NewOpenAIChatToGeminiWriter(rec, "claude-sonnet-4-6")
	w.WriteHeader(http.StatusOK)
	for _, frame := range []string{
		`data: {"choices":[{"index":0,"delta":{"content":"Reading"}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"toolu_1","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"main.go\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`,
		`data: [DONE]`,
	} {
		_, err := w.Write([]byte(frame + "\n\n"))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	assert.Equal(t, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Reading\"}],\"role\":\"model\"},\"index\":0}],\"modelVersion\":\"claude-sonnet-4-6\"}\n\n"+
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"args\":{\"path\":\"main.go\"},\"id\":\"toolu_1\",\"name\":\"read_file\"}}],\"role\":\"model\"},\"finishReason\":\"STOP\",\"index\":0}],\"modelVersion\":\"claude-sonnet-4-6\",\"usageMetadata\":{\"candidatesTokenCount\":7,\"promptTokenCount\":12,\"totalTokenCount\":19}}\n\n",
		rec.Body.String())
}

func TestOpenAIChatToGeminiWriterNonStreamReasoningAndNullToolArgs(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","reasoning":"reasoning from reasoning","tool_calls":[{"id":"call_1","function":{"name":"run","arguments":"null"}}]},"finish_reason":"tool_calls"}]}`))
	require.NoError(t, w.Finalize())

	got := gjson.ParseBytes(rec.Body.Bytes())
	assert.True(t, got.Get("candidates.0.content.parts.0.thought").Bool())
	assert.Equal(t, "reasoning from reasoning", got.Get("candidates.0.content.parts.0.text").String())
	assert.Equal(t, gjson.JSON, got.Get("candidates.0.content.parts.1.functionCall.args").Type)
	assert.Equal(t, `{}`, got.Get("candidates.0.content.parts.1.functionCall.args").Raw)
}

func TestOpenAIChatToGeminiWriterNonStreamPrefersReasoningContent(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","reasoning_content":"preferred reasoning","reasoning":"fallback reasoning","content":"answer"},"finish_reason":"stop"}]}`))
	require.NoError(t, w.Finalize())

	got := gjson.ParseBytes(rec.Body.Bytes())
	assert.True(t, got.Get("candidates.0.content.parts.0.thought").Bool())
	assert.Equal(t, "preferred reasoning", got.Get("candidates.0.content.parts.0.text").String())
}

func TestOpenAIChatToGeminiWriterStreamNullToolArgs(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "text/event-stream")
	w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"run","arguments":"null"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	assert.Contains(t, rec.Body.String(), `"args":{}`)
	assert.NotContains(t, rec.Body.String(), `"args":null`)
}

func TestOpenAIChatToGeminiWriterTranslatesNonStreamResponseAndError(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"length"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
	require.NoError(t, w.Finalize())
	assert.JSONEq(t, `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"MAX_TOKENS","index":0}],"modelVersion":"gpt-5.5","usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"totalTokenCount":4}}`, rec.Body.String())

	rec = httptest.NewRecorder()
	w = NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"error":{"message":"slow down","type":"rate_limit"}}`))
	require.NoError(t, w.Finalize())
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.JSONEq(t, `{"error":{"code":429,"message":"slow down","status":"RESOURCE_EXHAUSTED"}}`, rec.Body.String())
}

func TestGeminiToOpenAIChatBodyToolSchemaAndChoice(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
"tools":[{"functionDeclarations":[{"name":"list_plugin_accounts"}]}],
"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED"}}}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)
	assert.JSONEq(t, `{"type":"object","properties":{}}`, got.Get("tools.0.function.parameters").Raw)
	assert.Equal(t, "auto", got.Get("tool_choice").String())

	env, err := ParseGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"list_plugin_accounts"}]}]}`))
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, EmitOptions{TargetModel: "claude-sonnet-4-6"})
	require.NoError(t, err)
	assert.Equal(t, "object", gjson.GetBytes(prep.Body, "tools.0.input_schema.type").String())
}

func TestGeminiToOpenAIChatBodyKeepsImageParts(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[{"role":"user","parts":[
 {"text":"what is this"},
 {"inline_data":{"mime_type":"image/png","data":"iVBO"}},
 {"fileData":{"mimeType":"image/jpeg","fileUri":"https://example.com/a.jpg"}}]}]}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)
	assert.Equal(t, "data:image/png;base64,iVBO", got.Get("messages.0.content.1.image_url.url").String())
	assert.Equal(t, "https://example.com/a.jpg", got.Get("messages.0.content.2.image_url.url").String())
}

func TestOpenAIChatToGeminiWriterReportsTruncatedStream(t *testing.T) {
	for name, frames := range map[string][]string{
		"no terminal frame": {`data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}`},
		"upstream error":    {`data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}`, `data: {"error":{"message":"overloaded"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "text/event-stream")
			w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
			w.WriteHeader(http.StatusOK)
			for _, frame := range frames {
				_, err := w.Write([]byte(frame + "\n\n"))
				require.NoError(t, err)
			}
			require.ErrorIs(t, w.Finalize(), ErrStreamIncomplete)
		})
	}
}

func TestGeminiToOpenAIChatBodyRespectsAllowedNamesAndSchemaLiterals(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[
 {"role":"model","parts":[{"function_call":{"name":"a","args":{}}}]},
 {"role":"user","parts":[{"function_response":{"name":"a","response":{}}}]}],
"tools":[{"functionDeclarations":[
 {"name":"a","parameters":{"type":"OBJECT","properties":{"kind":{"type":"STRING","enum":["FOO"],"default":{"type":"KEEP"}}}}},
 {"name":"b"},{"name":"c"}]}],
"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":["a","b"]}}}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)
	assert.Equal(t, `["a","b"]`, got.Get("tools.#.function.name").Raw)
	assert.Equal(t, "required", got.Get("tool_choice").String())
	assert.Equal(t, "KEEP", got.Get("tools.0.function.parameters.properties.kind.default.type").String())
	assert.Equal(t, "string", got.Get("tools.0.function.parameters.properties.kind.type").String())
	assert.Equal(t, "call_gemini_0", got.Get("messages.1.tool_call_id").String())
}

func TestOpenAIChatToGeminiWriterRejectsEmptyStreamAndNamelessCalls(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "text/event-stream")
	w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), ErrStreamEmpty)
	assert.Empty(t, rec.Body.String())
}

func TestGeminiRequirementsKeepJSONModeAndCloudStorageMediaNative(t *testing.T) {
	for name, body := range map[string]string{
		"json mime":    `{"contents":[],"generationConfig":{"responseMimeType":"application/json"}}`,
		"json schema":  `{"contents":[],"generationConfig":{"responseJsonSchema":{"type":"object"}}}`,
		"snake mime":   `{"contents":[],"generation_config":{"response_mime_type":"application/json"}}`,
		"snake schema": `{"contents":[],"generation_config":{"response_schema":{"type":"OBJECT"}}}`,
	} {
		env, err := ParseGemini([]byte(body))
		require.NoError(t, err, name)
		assert.True(t, env.TranslationRequirements(router.EndpointGeminiGenerate).StructuredOutput, name)
	}
	_, files := geminiMediaRequirements([]byte(`{"contents":[{"parts":[{"fileData":{"mimeType":"image/png","fileUri":"gs://bucket/a.png"}}]}]}`))
	assert.True(t, files)
	_, files = geminiMediaRequirements([]byte(`{"contents":[{"parts":[{"fileData":{"mimeType":"image/png","fileUri":"https://example.com/a.png"}}]}]}`))
	assert.False(t, files)
}

func TestGeminiToOpenAIChatBodySnakeCaseToolsAndKeywordProperties(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
"tools":[{"function_declarations":[
 {"name":"a","parameters_json_schema":{"type":"OBJECT","properties":{"default":{"type":"STRING"},"enum":{"type":"INTEGER"}},"required":["default"]}},
 {"name":"b"}]}],
"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["a"]}}}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)
	assert.Equal(t, `["a"]`, got.Get("tools.#.function.name").Raw)
	assert.Equal(t, "string", got.Get("tools.0.function.parameters.properties.default.type").String())
	assert.Equal(t, "integer", got.Get("tools.0.function.parameters.properties.enum.type").String())
	assert.Equal(t, "a", got.Get("tool_choice.function.name").String())
}

func TestOpenAIChatToGeminiWriterKeepsNonStopFinishWithoutOutput(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "text/event-stream")
	w := NewOpenAIChatToGeminiWriter(rec, "gpt-5.5")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}` + "\n\ndata: [DONE]\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	assert.Contains(t, rec.Body.String(), `"finishReason":"SAFETY"`)
}

func TestGeminiToOpenAIChatBodyNumbersInt64SchemaLimits(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[{"role":"user","parts":[{"text":"plan"}]}],"tools":[{"functionDeclarations":[
 {"name":"update_steps","parameters":{"type":"OBJECT","properties":{"steps":{"type":"ARRAY","maxItems":"12","minItems":"1","items":{"type":"STRING","minLength":"2","maxLength":"80"}},"meta":{"type":"OBJECT","minProperties":"0","maxProperties":"4","properties":{"maxItems":{"type":"STRING","default":"12"}}}}}}]}]}`))
	require.NoError(t, err)
	params := gjson.GetBytes(body, "tools.0.function.parameters")

	assert.JSONEq(t, `{"type":"array","maxItems":12,"minItems":1,"items":{"type":"string","minLength":2,"maxLength":80}}`, params.Get("properties.steps").Raw)
	assert.Equal(t, "0", params.Get("properties.meta.minProperties").Raw)
	assert.Equal(t, "4", params.Get("properties.meta.maxProperties").Raw)
	assert.Equal(t, gjson.String, params.Get("properties.meta.properties.maxItems.default").Type)
}
